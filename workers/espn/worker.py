"""
ESPN Temporal worker entry point.

Connects to Temporal Cloud (TEMPORAL_NAMESPACE_ENDPOINT set) or a local dev server,
registers all ESPN workflows and activities on the 'espn-sync' task queue, creates the
weekly Tuesday 8 AM EST schedule and the daily roster schedule (idempotent),
then polls indefinitely.

Temporal Cloud env vars:
  TEMPORAL_NAMESPACE_ENDPOINT     e.g. ff-sims.b3i2g.tmprl-test.cloud:7233
  TEMPORAL_NAMESPACE              e.g. ff-sims.b3i2g
  TEMPORAL_API_KEY                API key

Local dev server fallback:
  TEMPORAL_HOST                default localhost:7233
  TEMPORAL_NAMESPACE           default "default"

Database:
  DATABASE_URL                 PostgreSQL connection string
"""
import asyncio
import logging
from concurrent.futures import ThreadPoolExecutor
from datetime import timedelta

from dotenv import load_dotenv
from temporalio.client import (
    Client,
    Schedule,
    ScheduleActionStartWorkflow,
    ScheduleAlreadyRunningError,
    ScheduleCalendarSpec,
    ScheduleRange,
    ScheduleSpec,
    ScheduleState,
    ScheduleUpdate,
    ScheduleUpdateInput,
)
from temporalio.service import RPCError, RPCStatusCode
from temporalio.worker import Worker

from activities.credentials import get_any_espn_credentials, get_espn_credentials, get_espn_leagues
from activities.draft import fetch_and_upsert_draft, mark_draft_fetched
from activities.expected_wins import calculate_and_store_expected_wins, get_matchup_years
from activities.player_status import mark_players_updated, update_active_players
from activities.roster_snapshots import capture_roster_snapshot, get_espn_roster_league_ids
from activities.schedule import fetch_and_upsert_schedule, mark_schedule_fetched
from activities.teams import fetch_and_upsert_teams, mark_teams_fetched
from activities.transactions import fetch_and_upsert_transactions, mark_transactions_fetched
from temporal_client import create_client
from workflows.dispatcher import ESPNSyncDispatcher
from workflows.draft import ESPNDraftSyncWorkflow
from workflows.expected_wins import ExpectedWinsBackfillWorkflow
from workflows.league_sync import LeagueESPNSyncWorkflow
from workflows.player_status import ESPNPlayerStatusSyncWorkflow
from workflows.roster_snapshots import ESPNRosterSnapshotDispatcher, ESPNRosterSnapshotWorkflow
from workflows.schedule import ESPNScheduleSyncWorkflow
from workflows.teams import ESPNTeamSyncWorkflow
from workflows.transactions import ESPNTransactionSyncWorkflow

load_dotenv()
logging.basicConfig(level=logging.INFO)
logger = logging.getLogger(__name__)

TASK_QUEUE = "espn-sync"
SCHEDULE_ID = "espn-sync-schedule"
ROSTER_SCHEDULE_ID = "espn-roster-snapshots-daily"
LEGACY_ROSTER_SCHEDULE_ID = "espn-roster-snapshot-1"
ROSTER_SCHEDULE_RETRY_SECONDS = 60
_ROSTER_RPC_TIMEOUT = timedelta(seconds=15)
_ROSTER_CUTOVER_PENDING = "Waiting for legacy ESPN roster schedule cutover"


async def register_schedule(client: Client) -> None:
    try:
        await client.create_schedule(
            SCHEDULE_ID,
            Schedule(
                action=ScheduleActionStartWorkflow(
                    ESPNSyncDispatcher.run,
                    id="espn-sync-dispatcher",
                    task_queue=TASK_QUEUE,
                ),
                spec=ScheduleSpec(
                    calendars=[
                        ScheduleCalendarSpec(
                            # Tuesday = 2 (0=Sunday)
                            day_of_week=[ScheduleRange(2)],
                            hour=[ScheduleRange(13)],    # 13:00 UTC = 8:00 AM EST
                            minute=[ScheduleRange(0)],
                        )
                    ]
                ),
            ),
        )
        logger.info("Registered schedule %s", SCHEDULE_ID)
    except Exception as exc:
        logger.info("Schedule %s already exists, skipping: %s", SCHEDULE_ID, exc)


def _activate_roster_schedule(update_input: ScheduleUpdateInput) -> ScheduleUpdate | None:
    schedule = update_input.description.schedule
    # Only clear the pause created by the cutover. Respect an operator pause.
    if not schedule.state.paused or schedule.state.note != _ROSTER_CUTOVER_PENDING:
        return None
    schedule.state.paused = False
    schedule.state.note = "ESPN roster schedule cutover complete"
    return ScheduleUpdate(schedule)


async def register_roster_snapshot_schedule(client: Client) -> bool:
    try:
        await client.create_schedule(
            ROSTER_SCHEDULE_ID,
            Schedule(
                action=ScheduleActionStartWorkflow(
                    ESPNRosterSnapshotDispatcher.run,
                    id=ROSTER_SCHEDULE_ID,
                    task_queue=TASK_QUEUE,
                    execution_timeout=timedelta(hours=2),
                ),
                spec=ScheduleSpec(
                    calendars=[ScheduleCalendarSpec(hour=[ScheduleRange(11)])],
                    time_zone_name="UTC",
                ),
                state=ScheduleState(paused=True, note=_ROSTER_CUTOVER_PENDING),
            ),
            rpc_timeout=_ROSTER_RPC_TIMEOUT,
        )
    except ScheduleAlreadyRunningError:
        pass

    legacy = client.get_schedule_handle(LEGACY_ROSTER_SCHEDULE_ID)
    try:
        previous = await legacy.describe(rpc_timeout=_ROSTER_RPC_TIMEOUT)
    except RPCError as exc:
        if exc.status != RPCStatusCode.NOT_FOUND:
            raise
    else:
        if not previous.schedule.state.paused:
            await legacy.pause(
                note=f"Replaced by {ROSTER_SCHEDULE_ID}",
                rpc_timeout=_ROSTER_RPC_TIMEOUT,
            )
            logger.info("Paused legacy roster schedule %s", LEGACY_ROSTER_SCHEDULE_ID)
            previous = await legacy.describe(rpc_timeout=_ROSTER_RPC_TIMEOUT)
        if previous.info.running_actions:
            return False

    daily = client.get_schedule_handle(ROSTER_SCHEDULE_ID)
    await daily.update(_activate_roster_schedule, rpc_timeout=_ROSTER_RPC_TIMEOUT)
    logger.info("Roster schedule registration complete for %s", ROSTER_SCHEDULE_ID)
    return True


async def _retry_roster_schedule_registration(client: Client) -> None:
    while True:
        try:
            if await register_roster_snapshot_schedule(client):
                return
            logger.info("Waiting for the legacy ESPN roster capture to finish")
        except Exception:
            logger.exception("ESPN roster schedule registration failed; will retry")
        await asyncio.sleep(ROSTER_SCHEDULE_RETRY_SECONDS)


async def main() -> None:
    client = await create_client()

    all_activities = [
        get_espn_leagues,
        get_espn_credentials,
        get_any_espn_credentials,
        fetch_and_upsert_teams,
        mark_teams_fetched,
        get_espn_roster_league_ids,
        capture_roster_snapshot,
        fetch_and_upsert_schedule,
        mark_schedule_fetched,
        fetch_and_upsert_draft,
        mark_draft_fetched,
        fetch_and_upsert_transactions,
        mark_transactions_fetched,
        update_active_players,
        mark_players_updated,
        get_matchup_years,
        calculate_and_store_expected_wins,
    ]

    all_workflows = [
        ESPNSyncDispatcher,
        LeagueESPNSyncWorkflow,
        ESPNTeamSyncWorkflow,
        ESPNRosterSnapshotDispatcher,
        ESPNRosterSnapshotWorkflow,
        ESPNScheduleSyncWorkflow,
        ESPNDraftSyncWorkflow,
        ESPNTransactionSyncWorkflow,
        ESPNPlayerStatusSyncWorkflow,
        ExpectedWinsBackfillWorkflow,
    ]

    with ThreadPoolExecutor(max_workers=20) as executor:
        worker = Worker(
            client,
            task_queue=TASK_QUEUE,
            workflows=all_workflows,
            activities=all_activities,
            activity_executor=executor,
        )
        logger.info("ESPN Temporal worker started on task queue '%s'", TASK_QUEUE)
        registrations = [
            asyncio.create_task(register_schedule(client)),
            asyncio.create_task(_retry_roster_schedule_registration(client)),
        ]
        try:
            await worker.run()
        finally:
            for registration in registrations:
                registration.cancel()
            await asyncio.gather(*registrations, return_exceptions=True)


if __name__ == "__main__":
    asyncio.run(main())
