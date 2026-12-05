import asyncio
from concurrent.futures import ThreadPoolExecutor
from contextlib import nullcontext
from datetime import UTC, datetime, timedelta
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock
from uuid import uuid4

import pytest
from temporalio import activity
from temporalio.client import ScheduleAlreadyRunningError, WorkflowFailureError
from temporalio.exceptions import ApplicationError
from temporalio.service import RPCError, RPCStatusCode
from temporalio.testing import WorkflowEnvironment
from temporalio.worker import Worker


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
                "player": {"id": espn_id, "fullName": name, "eligibleSlots": eligible, "proTeamId": 0},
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
                entry(-player_id + 1, 20, [1, 7, 20, 21], "Bench TQB"),
            ]}},
        ],
    }
    response = Mock(status_code=200)
    response.json.return_value = data
    get_league = Mock(return_value=response)
    monkeypatch.setattr("requests.get", get_league)
    return SimpleNamespace(
        module=roster_snapshots,
        params=roster_snapshots.RosterSnapshotRequest(league_id, 2026, "run-1"),
        team_ids=team_ids, external_id=external_id, player_id=player_id,
        player_db_id=player_db_id, data=data, get_league=get_league, response=response,
    )


def test_capture_saves_full_league_and_reuses_player_id(db_conn, pilot):
    result = pilot.module.capture_roster_snapshot(pilot.params)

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
        cur.execute("SELECT position FROM players WHERE espn_id = %s", (-pilot.player_id + 1,))
        assert cur.fetchone() == ("TQB",)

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
            {"espn_id": -pilot.player_id + 1, "lineup_slot_id": 20, "eligible_slot_ids": [1, 7, 20, 21]},
        ],
        pilot.team_ids[1]: [],
    }
    assert (result.team_count, result.player_count) == (2, 3)


def test_retry_returns_committed_capture_and_new_run_saves_again(db_conn, pilot):
    first = pilot.module.capture_roster_snapshot(pilot.params)
    pilot.data["settings"]["tradeSettings"].clear()

    assert pilot.module.capture_roster_snapshot(pilot.params) == first
    pilot.get_league.assert_called_once()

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

    with pytest.raises(RuntimeError, match="roster"):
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


def test_requests_only_roster_views_with_timeout(pilot):
    pilot.module.capture_roster_snapshot(pilot.params)

    (url,), kwargs = pilot.get_league.call_args
    assert url.endswith(f"/seasons/2026/segments/0/leagues/{pilot.external_id}")
    assert kwargs["params"] == {"view": ["mTeam", "mRoster", "mSettings"]}
    assert kwargs["cookies"] == {"espn_s2": "s2", "SWID": "swid"}
    assert kwargs["timeout"] == (5, 20)


def test_new_team_has_an_internal_id_before_weekly_sync(db_conn, pilot):
    pilot.data["teams"][0].update(id=3, name="New Team")

    pilot.module.capture_roster_snapshot(pilot.params)

    with db_conn.cursor() as cur:
        cur.execute("SELECT id, name FROM teams WHERE league_id = %s AND espn_id = 3", (pilot.params.league_id,))
        team_id, name = cur.fetchone()
        assert name == "New Team"
        cur.execute("SELECT rosters FROM espn_roster_snapshots WHERE league_id = %s", (pilot.params.league_id,))
        assert {"team_id": team_id, "players": []} in cur.fetchone()[0]


def test_conflicting_insert_returns_the_committed_capture(db_conn, pilot):
    pilot.data["teams"][0].update(id=3, name="Team only in the losing response")

    def fetch_after_other_attempt_commits(*args, **kwargs):
        db_conn.execute(
            """
            INSERT INTO espn_roster_snapshots
                (league_id, season, capture_key, captured_at, final_scoring_week,
                 slot_counts, scoring_items, rosters)
            VALUES (%s, 2026, 'run-1', '2026-12-04T11:00:00Z', 17, '{}', '[]', '[]')
            """,
            (pilot.params.league_id,),
        )
        db_conn.commit()
        return pilot.response

    pilot.get_league.side_effect = fetch_after_other_attempt_commits

    result = pilot.module.capture_roster_snapshot(pilot.params)

    assert result == pilot.module.RosterSnapshotResult("2026-12-04T11:00:00+00:00", 0, 0)
    assert db_conn.execute(
        "SELECT count(*) FROM teams WHERE league_id = %s AND espn_id = 3", (pilot.params.league_id,),
    ).fetchone() == (0,)


@pytest.mark.parametrize("problem", ["season", "duplicate_team", "duplicate_player", "invalid_settings"])
def test_invalid_provider_payload_is_retryable_and_does_not_persist(db_conn, pilot, problem):
    if problem == "season":
        pilot.data["seasonId"] = 2025
    elif problem == "duplicate_team":
        pilot.data["teams"][0]["id"] = 1
    elif problem == "duplicate_player":
        entries = pilot.data["teams"][1]["roster"]["entries"]
        entries.append(entries[0])
    else:
        pilot.data["settings"]["rosterSettings"]["lineupSlotCounts"] = []

    with pytest.raises(RuntimeError, match="ESPN"):
        pilot.module.capture_roster_snapshot(pilot.params)

    assert db_conn.execute(
        "SELECT count(*) FROM espn_roster_snapshots WHERE league_id = %s", (pilot.params.league_id,),
    ).fetchone() == (0,)


@pytest.mark.parametrize("unauthorized", [False, True])
async def test_temporal_result_and_retry_classification(db_conn, pilot, unauthorized):
    from workflows.roster_snapshots import ESPNRosterSnapshotWorkflow, RosterSnapshotParams

    if unauthorized:
        pilot.response.status_code = 401
    else:
        partial = Mock(status_code=200)
        partial.json.return_value = {**pilot.data, "teams": pilot.data["teams"][:1]}
        pilot.get_league.side_effect = [partial, pilot.response]

    async with await WorkflowEnvironment.start_time_skipping() as env:
        with ThreadPoolExecutor() as executor:
            async with Worker(
                env.client,
                task_queue="test-roster-snapshot",
                workflows=[ESPNRosterSnapshotWorkflow],
                activities=[pilot.module.capture_roster_snapshot],
                activity_executor=executor,
            ):
                handle = await env.client.start_workflow(
                    ESPNRosterSnapshotWorkflow.run,
                    RosterSnapshotParams(pilot.params.league_id, 2026),
                    id=f"test-capture-{uuid4()}",
                    task_queue="test-roster-snapshot",
                )
                if unauthorized:
                    with pytest.raises(WorkflowFailureError) as failure:
                        await handle.result()
                    assert failure.value.cause.cause.non_retryable
                    assert failure.value.cause.cause.type == "ESPNHTTP401"
                    assert pilot.get_league.call_count == 1
                    return
                result = await handle.result()

    assert type(result) is pilot.module.RosterSnapshotResult
    assert (result.team_count, result.player_count) == (2, 3)
    assert pilot.get_league.call_count == 2
    assert db_conn.execute(
        "SELECT capture_key FROM espn_roster_snapshots WHERE league_id = %s", (pilot.params.league_id,),
    ).fetchone() == (handle.first_execution_run_id,)


async def test_schedule_starts_daily_dispatcher_without_league_configuration(monkeypatch):
    import worker

    legacy = SimpleNamespace(describe=AsyncMock(side_effect=RPCError("missing", RPCStatusCode.NOT_FOUND, b"")))
    daily = SimpleNamespace(update=AsyncMock())
    client = SimpleNamespace(
        create_schedule=AsyncMock(),
        get_schedule_handle=lambda schedule_id: legacy if schedule_id == "espn-roster-snapshot-1" else daily,
    )
    monkeypatch.delenv("ESPN_ROSTER_SNAPSHOT_LEAGUE_ID", raising=False)

    await worker.register_roster_snapshot_schedule(client)

    schedule_id, schedule = client.create_schedule.call_args.args
    assert schedule_id == "espn-roster-snapshots-daily"
    assert schedule.action.workflow == "ESPNRosterSnapshotDispatcher"
    assert schedule.action.args == []
    assert schedule.action.task_queue == "espn-sync"
    assert schedule.spec.calendars[0].hour[0].start == 11
    assert schedule.spec.time_zone_name == "UTC"
    assert schedule.action.execution_timeout == timedelta(hours=2)
    assert schedule.state.paused
    daily.update.assert_awaited_once()


@pytest.mark.parametrize(
    ("now", "season"),
    [(datetime(2027, 1, 1, tzinfo=UTC), 2026), (datetime(2027, 7, 1, tzinfo=UTC), 2027)],
)
async def test_daily_workflow_selects_the_football_season(monkeypatch, now, season):
    from workflows import roster_snapshots

    execute = AsyncMock()
    monkeypatch.setattr(roster_snapshots.workflow, "execute_activity", execute)
    monkeypatch.setattr(roster_snapshots.workflow, "now", lambda: now)
    monkeypatch.setattr(
        roster_snapshots.workflow, "info", lambda: SimpleNamespace(first_execution_run_id="roster-run"),
    )

    await roster_snapshots.ESPNRosterSnapshotWorkflow().run(roster_snapshots.RosterSnapshotParams(1))

    assert execute.call_args.args[1].season == season


def test_dispatcher_discovers_registered_active_espn_leagues(db_conn, monkeypatch):
    from activities import roster_snapshots

    registered, unregistered, deleted, sleeper, empty_s2, empty_swid = [
        f"roster-test-{uuid4()}" for _ in range(6)
    ]
    with db_conn.cursor() as cur:
        cur.execute(
            """
            INSERT INTO leagues (platform, external_id, deleted_at) VALUES
                ('ESPN', %s, NULL), ('ESPN', %s, NULL), ('ESPN', %s, now()),
                ('Sleeper', %s, NULL), ('ESPN', %s, NULL), ('ESPN', %s, NULL)
            RETURNING id
            """,
            (registered, unregistered, deleted, sleeper, empty_s2, empty_swid),
        )
        included_id, *excluded_ids = [row[0] for row in cur.fetchall()]
        cur.executemany(
            "INSERT INTO espn_league_credentials (espn_league_id, espn_s2, swid) VALUES (%s, %s, %s)",
            [
                (registered, "s2", "swid"), (deleted, "s2", "swid"), (sleeper, "s2", "swid"),
                (empty_s2, "", "swid"), (empty_swid, "s2", ""),
            ],
        )
    # Use the fixture transaction so the discovery rows roll back after this test.
    monkeypatch.setattr(roster_snapshots, "get_connection", lambda: nullcontext(db_conn))

    league_ids = roster_snapshots.get_espn_roster_league_ids()

    assert included_id in league_ids
    assert set(excluded_ids).isdisjoint(league_ids)
    assert league_ids == sorted(set(league_ids))


@pytest.mark.parametrize("failed_league", [None, 101])
async def test_dispatcher_runs_independent_capture_workflows(failed_league):
    from activities.roster_snapshots import RosterSnapshotRequest, RosterSnapshotResult
    from workflows.roster_snapshots import ESPNRosterSnapshotDispatcher, ESPNRosterSnapshotWorkflow

    started = {}

    @activity.defn(name="get_espn_roster_league_ids")
    async def get_leagues() -> list[int]:
        return [101, 102]

    @activity.defn(name="capture_roster_snapshot")
    async def capture(request: RosterSnapshotRequest) -> RosterSnapshotResult:
        started[request.league_id] = request
        if request.league_id == failed_league:
            raise ApplicationError("test ESPN access rejection", type="ESPNHTTP401", non_retryable=True)
        return RosterSnapshotResult("2026-12-05T11:00:00+00:00", 2, 3)

    async with await WorkflowEnvironment.start_time_skipping() as env:
        async with Worker(
            env.client,
            task_queue="test-roster-dispatcher",
            workflows=[ESPNRosterSnapshotDispatcher, ESPNRosterSnapshotWorkflow],
            activities=[get_leagues, capture],
        ):
            handle = await env.client.start_workflow(
                ESPNRosterSnapshotDispatcher.run,
                id=f"test-roster-dispatcher-{uuid4()}",
                task_queue="test-roster-dispatcher",
            )
            if failed_league is None:
                assert await handle.result() == 2
            else:
                with pytest.raises(WorkflowFailureError) as failure:
                    await handle.result()
                assert failure.value.cause.message == "ESPN roster snapshots failed for 1 of 2 leagues: 101 (ESPNHTTP401)"

    assert set(started) == {101, 102}
    assert started[101].season == started[102].season
    assert started[101].capture_key != started[102].capture_key


async def test_worker_polls_and_retries_when_roster_registration_is_denied(monkeypatch):
    import worker

    polling = asyncio.Event()
    registered = asyncio.Event()
    attempts = []

    async def register(client):
        attempts.append(polling.is_set())
        if len(attempts) == 1:
            raise RPCError("denied", RPCStatusCode.PERMISSION_DENIED, b"")
        registered.set()
        return True

    async def poll():
        polling.set()
        await asyncio.wait_for(registered.wait(), timeout=2)

    monkeypatch.setattr(worker, "create_client", AsyncMock())
    monkeypatch.setattr(worker, "register_schedule", AsyncMock())
    monkeypatch.setattr(worker, "register_roster_snapshot_schedule", register)
    monkeypatch.setattr(worker, "ROSTER_SCHEDULE_RETRY_SECONDS", 0, raising=False)
    monkeypatch.setattr(worker, "Worker", lambda *args, **kwargs: SimpleNamespace(run=poll))

    await worker.main()

    assert attempts == [True, True]


async def test_legacy_roster_schedule_pauses_and_drains_before_daily_activation():
    import worker

    legacy_state = SimpleNamespace(paused=False)
    legacy_info = SimpleNamespace(running_actions=[object()])
    legacy = SimpleNamespace(
        describe=AsyncMock(return_value=SimpleNamespace(
            schedule=SimpleNamespace(state=legacy_state), info=legacy_info,
        )),
        pause=AsyncMock(side_effect=lambda **kwargs: setattr(legacy_state, "paused", True)),
    )
    daily = SimpleNamespace(update=AsyncMock())
    client = SimpleNamespace(
        create_schedule=AsyncMock(side_effect=ScheduleAlreadyRunningError()),
        get_schedule_handle=lambda schedule_id: legacy if schedule_id == "espn-roster-snapshot-1" else daily,
    )

    assert await worker.register_roster_snapshot_schedule(client) is False
    legacy.pause.assert_awaited_once()
    daily.update.assert_not_awaited()

    legacy_info.running_actions.clear()
    assert await worker.register_roster_snapshot_schedule(client) is True
    legacy.pause.assert_awaited_once()
    daily.update.assert_awaited_once()


async def test_dispatcher_bounds_discovery_and_each_child_execution(monkeypatch):
    from workflows import roster_snapshots

    discovery = AsyncMock(return_value=[101, 102])
    capture = AsyncMock()
    monkeypatch.setattr(roster_snapshots.workflow, "execute_activity", discovery)
    monkeypatch.setattr(roster_snapshots.workflow, "execute_child_workflow", capture)
    monkeypatch.setattr(roster_snapshots.workflow, "now", lambda: datetime(2026, 12, 5, tzinfo=UTC))
    monkeypatch.setattr(
        roster_snapshots.workflow, "info", lambda: SimpleNamespace(first_execution_run_id="dispatch-run"),
    )

    assert await roster_snapshots.ESPNRosterSnapshotDispatcher().run() == 2
    assert discovery.await_args.kwargs["schedule_to_close_timeout"] == timedelta(minutes=30)
    assert [call.kwargs["execution_timeout"] for call in capture.await_args_list] == [
        timedelta(hours=1), timedelta(hours=1),
    ]


async def test_dispatcher_caps_concurrency_without_skipping_leagues(monkeypatch):
    from workflows import roster_snapshots

    league_ids = [101, 102, 103, 104, 105]
    started = []
    in_flight = 0
    peak = 0

    async def capture(workflow_run, params, **kwargs):
        nonlocal in_flight, peak
        started.append(params.league_id)
        in_flight += 1
        peak = max(peak, in_flight)
        await asyncio.sleep(0)
        in_flight -= 1

    monkeypatch.setattr(roster_snapshots.workflow, "execute_activity", AsyncMock(return_value=league_ids))
    monkeypatch.setattr(roster_snapshots.workflow, "execute_child_workflow", capture)
    monkeypatch.setattr(roster_snapshots.workflow, "now", lambda: datetime(2026, 12, 5, tzinfo=UTC))
    monkeypatch.setattr(
        roster_snapshots.workflow, "info", lambda: SimpleNamespace(first_execution_run_id="dispatch-run"),
    )

    assert await roster_snapshots.ESPNRosterSnapshotDispatcher().run() == len(league_ids)
    assert started == league_ids
    assert peak == 2


async def test_empty_league_discovery_warns_without_launching_captures(monkeypatch):
    from workflows import roster_snapshots

    logger = Mock()
    capture = AsyncMock()
    monkeypatch.setattr(roster_snapshots.workflow, "logger", logger)
    monkeypatch.setattr(roster_snapshots.workflow, "execute_activity", AsyncMock(return_value=[]))
    monkeypatch.setattr(roster_snapshots.workflow, "execute_child_workflow", capture)
    monkeypatch.setattr(roster_snapshots.workflow, "now", lambda: datetime(2026, 12, 5, tzinfo=UTC))
    monkeypatch.setattr(
        roster_snapshots.workflow, "info", lambda: SimpleNamespace(first_execution_run_id="dispatch-run"),
    )

    assert await roster_snapshots.ESPNRosterSnapshotDispatcher().run() == 0
    logger.warning.assert_called_once_with("No eligible ESPN leagues for daily roster snapshots")
    capture.assert_not_awaited()
