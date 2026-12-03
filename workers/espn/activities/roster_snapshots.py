from dataclasses import dataclass
from datetime import UTC, datetime

from espn_api.football import League
from espn_api.football.constant import POSITION_MAP
from psycopg.types.json import Jsonb
from temporalio import activity

from activities.player_identity import resolve_player
from db import get_connection

_PLAYER_POSITIONS = {
    "QB", "RB", "WR", "TE", "D/ST", "K", "P", "HC", "DT", "DE", "LB", "CB", "S",
}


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


def _read_rosters(teams, team_ids):
    rosters = []
    players = {}
    seen_teams = set()
    for team in teams:
        espn_team_id = team["id"]
        if espn_team_id in seen_teams or espn_team_id not in team_ids:
            raise ValueError(f"Unexpected ESPN team ID {espn_team_id} in roster response")
        seen_teams.add(espn_team_id)
        members = []
        for entry in team["roster"]["entries"]:
            player = entry["playerPoolEntry"]["player"]
            espn_id = player["id"]
            if not espn_id or espn_id != entry["playerId"] or espn_id in players:
                raise ValueError(f"Unexpected ESPN player ID {espn_id} in roster response")
            eligible = player["eligibleSlots"]
            position = next(
                (POSITION_MAP[slot] for slot in eligible if POSITION_MAP.get(slot) in _PLAYER_POSITIONS),
                "",
            )
            players[espn_id] = (player["fullName"], position)
            members.append({
                "espn_id": espn_id,
                "lineup_slot_id": entry["lineupSlotId"],
                "eligible_slot_ids": eligible,
            })
        rosters.append({"team_id": team_ids[espn_team_id], "players": members})
    return rosters, players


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
        cur.execute(
            "SELECT espn_id, id FROM teams WHERE league_id = %s AND deleted_at IS NULL",
            (request.league_id,),
        )
        team_ids = dict(cur.fetchall())

    league = League(
        league_id=int(external_id), year=request.season,
        espn_s2=espn_s2, swid=swid, fetch_league=False,
    )
    data = league.espn_request.get_league()
    captured_at = datetime.now(UTC)
    try:
        if data["seasonId"] != request.season:
            raise ValueError(f"ESPN roster response did not match season {request.season}")
        settings = data["settings"]
        teams = data["teams"]
        if not teams or len(teams) != settings["size"]:
            raise ValueError("Incomplete team list in ESPN roster response")
        slot_counts = settings["rosterSettings"]["lineupSlotCounts"]
        scoring_items = settings["scoringSettings"]["scoringItems"]
        final_week = data["status"]["finalScoringPeriod"]
        deadline_ms = settings["tradeSettings"].get("deadlineDate") or 0
        deadline = datetime.fromtimestamp(deadline_ms / 1000, UTC) if deadline_ms > 0 else None
        rosters, players = _read_rosters(teams, team_ids)
    except (KeyError, TypeError, OverflowError) as exc:
        raise ValueError("Missing or invalid data in ESPN roster response") from exc

    with get_connection() as conn, conn.cursor() as cur:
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
            existing = _find_capture(cur, key)
            if existing is None:
                raise RuntimeError("Concurrent ESPN roster snapshot disappeared")
            return existing

        for espn_id in sorted(players):
            resolve_player(cur, espn_id, *players[espn_id])
    return _result(captured_at, rosters)
