from dataclasses import dataclass
from datetime import UTC, datetime
from math import isfinite

import requests

from espn_api.football import League
from espn_api.football.player import Player
from psycopg.types.json import Jsonb
from temporalio import activity
from temporalio.exceptions import ApplicationError

from activities.player_identity import resolve_player
from db import get_connection

@dataclass
class RosterSnapshotRequest:
    league_id: int
    season: int
    capture_key: str


@dataclass
class RosterSnapshotResult:
    captured_at: str
    team_count: int
    player_count: int


def _result(captured_at, rosters) -> RosterSnapshotResult:
    return RosterSnapshotResult(
        captured_at=captured_at.astimezone(UTC).isoformat(),
        team_count=len(rosters),
        player_count=sum(len(team["players"]) for team in rosters),
    )


def _find_capture(cur, key) -> RosterSnapshotResult | None:
    cur.execute(
        "SELECT captured_at, rosters FROM espn_roster_snapshots "
        "WHERE league_id = %s AND season = %s AND capture_key = %s",
        key,
    )
    row = cur.fetchone()
    return _result(*row) if row is not None else None


def _fetch_roster_data(external_id: str, season: int, espn_s2: str, swid: str):
    espn = League(
        league_id=int(external_id), year=season,
        espn_s2=espn_s2, swid=swid, fetch_league=False,
    ).espn_request
    # In espn-api 0.46, league_get and its 401 fallback have no timeout option.
    response = requests.get(
        espn.LEAGUE_ENDPOINT,
        params={"view": ["mTeam", "mRoster", "mSettings"]},
        cookies=espn.cookies,
        timeout=(5, 20),
    )
    if response.status_code in (401, 403, 404):
        raise ApplicationError(
            f"ESPN roster request was rejected (HTTP {response.status_code})",
            type=f"ESPNHTTP{response.status_code}",
            non_retryable=True,
        )
    response.raise_for_status()
    return response.json()


def _read_rosters(teams, season: int):
    rosters = {}
    players = {}
    for team in teams:
        espn_team_id = team["id"]
        if type(espn_team_id) is not int or espn_team_id <= 0 or espn_team_id in rosters:
            raise RuntimeError("Missing, invalid or duplicate ESPN team ID in roster response")
        members = []
        for entry in team["roster"]["entries"]:
            player = entry["playerPoolEntry"]["player"]
            espn_id = player["id"]
            if type(espn_id) is not int or not espn_id or espn_id != entry["playerId"] or espn_id in players:
                raise RuntimeError("Missing, invalid or duplicate ESPN player ID in roster response")
            eligible = player["eligibleSlots"]
            slot_id = entry["lineupSlotId"]
            if (
                type(slot_id) is not int
                or not isinstance(eligible, list)
                or any(type(slot) is not int for slot in eligible)
                or not isinstance(player["fullName"], str)
            ):
                raise RuntimeError("Missing or invalid ESPN player eligibility in roster response")

            # Use the same position parser as the weekly ESPN sync.
            players[espn_id] = (player["fullName"], Player(entry, season).position)
            members.append({
                "espn_id": espn_id,
                "lineup_slot_id": slot_id,
                "eligible_slot_ids": eligible,
            })
        rosters[espn_team_id] = members
    return rosters, players


def _settings(data, season: int):
    if data["seasonId"] != season:
        raise RuntimeError(f"ESPN roster response did not match season {season}")
    settings = data["settings"]
    slot_counts = settings["rosterSettings"]["lineupSlotCounts"]
    scoring_items = settings["scoringSettings"]["scoringItems"]
    if not isinstance(slot_counts, dict) or not slot_counts or any(
        not slot.isascii() or not slot.isdecimal() or type(count) is not int or count < 0
        for slot, count in slot_counts.items()
    ):
        raise RuntimeError("Invalid ESPN lineup slot counts")
    if not isinstance(scoring_items, list) or any(
        type(item["statId"]) is not int or not isfinite(item["points"])
        or any(not isfinite(points) for points in item.get("pointsOverrides", {}).values())
        for item in scoring_items
    ):
        raise RuntimeError("Invalid ESPN scoring items")
    final_week = data["status"]["finalScoringPeriod"]
    if type(final_week) is not int or final_week <= 0:
        raise RuntimeError("Invalid ESPN final scoring week")
    deadline_ms = settings["tradeSettings"].get("deadlineDate") or 0
    deadline = datetime.fromtimestamp(deadline_ms / 1000, UTC) if deadline_ms > 0 else None
    return slot_counts, scoring_items, final_week, deadline


def _resolve_team_ids(cur, league_id: int, teams, members):
    cur.execute(
        "SELECT espn_id, id FROM teams WHERE league_id = %s AND deleted_at IS NULL",
        (league_id,),
    )
    team_ids = dict(cur.fetchall())
    for team in sorted(teams, key=lambda team: team["id"]):
        espn_team_id = team["id"]
        if espn_team_id in team_ids:
            continue
        owner_ids = team.get("owners", [])
        owner = next((member for member in members if member["id"] in owner_ids), {})
        owner_name = " ".join(filter(None, (owner.get("firstName"), owner.get("lastName"))))
        name = team.get("name") or " ".join(filter(None, (team.get("location"), team.get("nickname"))))
        if not name:
            raise RuntimeError("Missing team name in ESPN roster response")
        cur.execute(
            """
            INSERT INTO teams (espn_id, league_id, name, owner, created_at, updated_at)
            VALUES (%s, %s, %s, %s, NOW(), NOW())
            ON CONFLICT (espn_id, league_id) DO NOTHING
            RETURNING id
            """,
            (espn_team_id, league_id, name, owner_name),
        )
        row = cur.fetchone()
        if row is None:
            cur.execute(
                "SELECT id FROM teams WHERE league_id = %s AND espn_id = %s AND deleted_at IS NULL",
                (league_id, espn_team_id),
            )
            row = cur.fetchone()
        if row is None:
            raise ValueError(f"ESPN team {espn_team_id} is archived in API league {league_id}")
        team_ids[espn_team_id] = row[0]
    return team_ids


@activity.defn
def get_espn_roster_league_ids() -> list[int]:
    """List internal IDs of registered ESPN leagues eligible for roster capture."""
    with get_connection() as conn:
        rows = conn.execute(
            """
            SELECT l.id
            FROM leagues l
            JOIN espn_league_credentials c ON c.espn_league_id = l.external_id
            WHERE l.platform = 'ESPN' AND l.deleted_at IS NULL
              AND c.espn_s2 <> '' AND c.swid <> ''
            ORDER BY l.id
            """
        ).fetchall()
    return [row[0] for row in rows]


@activity.defn
def capture_roster_snapshot(request: RosterSnapshotRequest) -> RosterSnapshotResult:
    key = (request.league_id, request.season, request.capture_key)
    with get_connection() as conn, conn.cursor() as cur:
        existing = _find_capture(cur, key)
        if existing is not None:
            return existing

        cur.execute(
            "SELECT l.external_id, c.espn_s2, c.swid "
            "FROM leagues l JOIN espn_league_credentials c ON c.espn_league_id = l.external_id "
            "WHERE l.id = %s AND l.platform = 'ESPN' AND l.deleted_at IS NULL",
            (request.league_id,),
        )
        credentials = cur.fetchone()
        if credentials is None or not all(credentials):
            raise ValueError(f"No credentials for ESPN API league {request.league_id}")
        external_id, espn_s2, swid = credentials

    data = _fetch_roster_data(external_id, request.season, espn_s2, swid)
    captured_at = datetime.now(UTC)
    try:
        slot_counts, scoring_items, final_week, deadline = _settings(data, request.season)
        teams = data["teams"]
        if not isinstance(teams, list) or not teams or len(teams) != data["settings"]["size"]:
            raise RuntimeError("Incomplete team list in ESPN roster response")
        team_rosters, players = _read_rosters(teams, request.season)
    except (AttributeError, KeyError, TypeError, OverflowError) as exc:
        raise RuntimeError("Missing or invalid data in ESPN roster response") from exc

    with get_connection() as conn, conn.cursor() as cur:
        team_ids = _resolve_team_ids(cur, request.league_id, teams, data.get("members", []))
        rosters = [
            {"team_id": team_ids[espn_team_id], "players": members}
            for espn_team_id, members in team_rosters.items()
        ]
        cur.execute(
            """
            INSERT INTO espn_roster_snapshots
                (league_id, season, capture_key, captured_at, final_scoring_week,
                 trade_deadline_at, slot_counts, scoring_items, rosters)
            VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s)
            ON CONFLICT (league_id, season, capture_key) DO NOTHING
            RETURNING captured_at
            """,
            (*key, captured_at, final_week, deadline, Jsonb(slot_counts), Jsonb(scoring_items), Jsonb(rosters)),
        )
        if cur.fetchone() is None:
            # Discard any teams inserted by this attempt before returning the winner.
            conn.rollback()
            existing = _find_capture(cur, key)
            if existing is None:
                raise RuntimeError("Concurrent ESPN roster snapshot disappeared")
            return existing

        # Ensure canonical player rows exist. The snapshot retains provider IDs
        # so readers can use the current identity mapping.
        for espn_id in sorted(players):
            resolve_player(cur, espn_id, *players[espn_id])
    return _result(captured_at, rosters)
