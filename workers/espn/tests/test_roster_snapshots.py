from datetime import UTC, datetime
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock
from uuid import uuid4

import pytest


@pytest.fixture
def pilot(db_conn, monkeypatch):
    from activities import roster_snapshots

    external_id = str(uuid4().int % 10**12)
    player_id = -(uuid4().int % 10**12)
    with db_conn.cursor() as cur:
        cur.execute(
            "INSERT INTO leagues (platform, external_id) VALUES ('ESPN', %s) RETURNING id",
            (external_id,),
        )
        league_id = cur.fetchone()[0]
        cur.execute(
            "INSERT INTO espn_league_credentials (espn_league_id, espn_s2, swid) "
            "VALUES (%s, 's2', 'swid')",
            (external_id,),
        )
        cur.execute(
            "INSERT INTO teams (espn_id, league_id) VALUES (1, %s), (2, %s) RETURNING id",
            (league_id, league_id),
        )
        team_ids = [row[0] for row in cur.fetchall()]
        cur.execute(
            "INSERT INTO players (espn_id, sleeper_id) VALUES (%s, %s) RETURNING id",
            (player_id, f"sleeper-{external_id}"),
        )
        player_db_id = cur.fetchone()[0]
    db_conn.commit()

    def entry(espn_id, slot, eligible, name):
        return {
            "playerId": espn_id,
            "lineupSlotId": slot,
            "playerPoolEntry": {
                "player": {"id": espn_id, "fullName": name, "eligibleSlots": eligible},
            },
        }

    data = {
        "seasonId": 2026,
        "status": {"finalScoringPeriod": 17},
        "settings": {
            "size": 2,
            "rosterSettings": {"lineupSlotCounts": {"23": 1, "0": 2, "20": 5, "21": 1, "16": 1}},
            "scoringSettings": {
                "scoringItems": [{"statId": 53, "points": 0.5, "pointsOverrides": {"16": 0}}],
            },
            "tradeSettings": {"deadlineDate": 1796371200000},
        },
        "teams": [
            {"id": 2, "roster": {"entries": []}},
            {"id": 1, "roster": {"entries": [
                entry(player_id, 16, [16, 20, 21], "Test D/ST"),
                entry(-player_id, 21, [2, 7, 20, 21, 23], "Reserve RB"),
                entry(-player_id + 1, 20, [0, 7, 20, 21], "Bench QB"),
            ]}},
        ],
    }
    get_league = Mock(return_value=data)
    league = Mock(return_value=SimpleNamespace(espn_request=SimpleNamespace(get_league=get_league)))
    monkeypatch.setattr(roster_snapshots, "League", league)
    return SimpleNamespace(
        module=roster_snapshots,
        params=roster_snapshots.RosterSnapshotRequest(league_id, 2026, "run-1"),
        team_ids=team_ids, external_id=external_id, player_id=player_id,
        player_db_id=player_db_id, data=data, league=league, get_league=get_league,
    )


def test_capture_saves_full_league_and_reuses_player_id(db_conn, pilot):
    result = pilot.module.capture_roster_snapshot(pilot.params)

    pilot.league.assert_called_once_with(
        league_id=int(pilot.external_id), year=2026, espn_s2="s2", swid="swid", fetch_league=False,
    )
    with db_conn.cursor() as cur:
        cur.execute(
            "SELECT captured_at, trade_deadline_at, final_scoring_week, slot_counts, scoring_items, rosters "
            "FROM espn_roster_snapshots WHERE league_id = %s AND season = 2026 AND capture_key = 'run-1'",
            (pilot.params.league_id,),
        )
        captured_at, deadline, final_week, slots, scoring, rosters = cur.fetchone()
        cur.execute(
            "SELECT id, sleeper_id FROM players WHERE espn_id = %s",
            (pilot.player_id,),
        )
        assert cur.fetchone() == (pilot.player_db_id, f"sleeper-{pilot.external_id}")
        cur.execute("SELECT sleeper_id FROM players WHERE espn_id = %s", (-pilot.player_id,))
        assert cur.fetchone() == ("",)

    assert datetime.fromisoformat(result.captured_at).tzinfo == UTC
    assert datetime.fromisoformat(result.captured_at) == captured_at
    assert deadline == datetime(2026, 12, 4, 8, tzinfo=UTC)
    assert final_week == 17
    assert slots == {"23": 1, "0": 2, "20": 5, "21": 1, "16": 1}
    assert scoring == [{"statId": 53, "points": 0.5, "pointsOverrides": {"16": 0}}]
    players_by_team = {team["team_id"]: team["players"] for team in rosters}
    assert players_by_team == {
        pilot.team_ids[0]: [
            {"espn_id": pilot.player_id, "lineup_slot_id": 16, "eligible_slot_ids": [16, 20, 21]},
            {"espn_id": -pilot.player_id, "lineup_slot_id": 21, "eligible_slot_ids": [2, 7, 20, 21, 23]},
            {"espn_id": -pilot.player_id + 1, "lineup_slot_id": 20, "eligible_slot_ids": [0, 7, 20, 21]},
        ],
        pilot.team_ids[1]: [],
    }
    assert (result.team_count, result.player_count) == (2, 3)


def test_retry_returns_committed_capture_and_new_run_saves_again(db_conn, pilot):
    first = pilot.module.capture_roster_snapshot(pilot.params)
    pilot.data["settings"]["tradeSettings"].clear()

    assert pilot.module.capture_roster_snapshot(pilot.params) == first
    pilot.get_league.assert_called_once_with()

    second = pilot.module.RosterSnapshotRequest(pilot.params.league_id, 2026, "run-2")
    pilot.module.capture_roster_snapshot(second)
    with db_conn.cursor() as cur:
        cur.execute(
            "SELECT capture_key, trade_deadline_at IS NULL FROM espn_roster_snapshots "
            "WHERE league_id = %s ORDER BY capture_key",
            (pilot.params.league_id,),
        )
        assert cur.fetchall() == [("run-1", False), ("run-2", True)]


def test_missing_team_roster_fails_capture(db_conn, pilot):
    del pilot.data["teams"][0]["roster"]

    with pytest.raises(ValueError, match="roster"):
        pilot.module.capture_roster_snapshot(pilot.params)

    with db_conn.cursor() as cur:
        cur.execute("SELECT count(*) FROM espn_roster_snapshots WHERE league_id = %s", (pilot.params.league_id,))
        assert cur.fetchone() == (0,)
        cur.execute("SELECT count(*) FROM players WHERE espn_id = %s", (-pilot.player_id,))
        assert cur.fetchone() == (0,)


def test_failed_player_write_rolls_back_capture(db_conn, pilot, monkeypatch):
    original = pilot.module.resolve_player

    def fail_after_resolve(cur, espn_id, name, position):
        player_db_id = original(cur, espn_id, name, position)
        if espn_id == -pilot.player_id:
            raise RuntimeError("test write failure")
        return player_db_id

    monkeypatch.setattr(pilot.module, "resolve_player", fail_after_resolve)
    with pytest.raises(RuntimeError, match="test write failure"):
        pilot.module.capture_roster_snapshot(pilot.params)

    with db_conn.cursor() as cur:
        cur.execute("SELECT count(*) FROM espn_roster_snapshots WHERE league_id = %s", (pilot.params.league_id,))
        assert cur.fetchone() == (0,)
        cur.execute("SELECT count(*) FROM players WHERE espn_id = %s", (-pilot.player_id,))
        assert cur.fetchone() == (0,)


async def test_workflow_calls_capture_with_stable_run_id(monkeypatch):
    from workflows import roster_snapshots

    result = roster_snapshots.RosterSnapshotResult("2026-12-04T11:00:00+00:00", 2, 3)
    execute = AsyncMock(return_value=result)
    monkeypatch.setattr(roster_snapshots.workflow, "execute_activity", execute)
    monkeypatch.setattr(
        roster_snapshots.workflow, "info", lambda: SimpleNamespace(first_execution_run_id="first-run"),
    )
    params = roster_snapshots.RosterSnapshotParams(1, 2026)

    assert await roster_snapshots.ESPNRosterSnapshotWorkflow().run(params) == result
    execute.assert_awaited_once()
    assert execute.call_args.args == (
        roster_snapshots.capture_roster_snapshot, roster_snapshots.RosterSnapshotRequest(1, 2026, "first-run"),
    )
