import asyncio
from dataclasses import dataclass
from datetime import timedelta

from temporalio import workflow
from temporalio.exceptions import ApplicationError

with workflow.unsafe.imports_passed_through():
    from activities.roster_snapshots import (
        RosterSnapshotRequest,
        RosterSnapshotResult,
        capture_roster_snapshot,
        get_espn_roster_league_ids,
    )
    from workflows.retry import DB_WRITE_RETRY


@dataclass
class RosterSnapshotParams:
    league_id: int
    season: int | None = None


def _current_season() -> int:
    # Keep the January playoffs in the prior football season and switch before preseason.
    now = workflow.now()
    return now.year if now.month >= 7 else now.year - 1


@workflow.defn
class ESPNRosterSnapshotWorkflow:
    @workflow.run
    async def run(self, params: RosterSnapshotParams) -> RosterSnapshotResult:
        season = params.season
        if season is None:
            season = _current_season()
        return await workflow.execute_activity(
            capture_roster_snapshot,
            RosterSnapshotRequest(
                league_id=params.league_id,
                season=season,
                capture_key=workflow.info().first_execution_run_id,
            ),
            start_to_close_timeout=timedelta(minutes=2),
            schedule_to_close_timeout=timedelta(hours=1),
            retry_policy=DB_WRITE_RETRY,
        )


MAX_CONCURRENT_CAPTURES = 2


def _failure_type(error: BaseException) -> str:
    # Child failures wrap the activity's ApplicationError; report its type (e.g. ESPNHTTP401).
    while error.__cause__ is not None:
        error = error.__cause__
    return getattr(error, "type", None) or type(error).__name__


@workflow.defn
class ESPNRosterSnapshotDispatcher:
    @workflow.run
    async def run(self) -> int:
        season = _current_season()
        league_ids = await workflow.execute_activity(
            get_espn_roster_league_ids,
            start_to_close_timeout=timedelta(seconds=30),
            schedule_to_close_timeout=timedelta(minutes=30),
            retry_policy=DB_WRITE_RETRY,
        )
        if not league_ids:
            workflow.logger.warning("No eligible ESPN leagues for daily roster snapshots")
            return 0
        run_id = workflow.info().first_execution_run_id
        # Bound simultaneous ESPN requests and cross-league players-table writes.
        slots = asyncio.Semaphore(MAX_CONCURRENT_CAPTURES)

        async def capture(league_id: int) -> RosterSnapshotResult:
            async with slots:
                return await workflow.execute_child_workflow(
                    ESPNRosterSnapshotWorkflow.run,
                    RosterSnapshotParams(league_id, season),
                    id=f"espn-roster-snapshot-{league_id}-{run_id}",
                    execution_timeout=timedelta(hours=1),
                )

        results = await asyncio.gather(
            *(capture(league_id) for league_id in league_ids),
            return_exceptions=True,
        )
        failed = [
            f"{league_id} ({_failure_type(result)})"
            for league_id, result in zip(league_ids, results)
            if isinstance(result, BaseException)
        ]
        if failed:
            raise ApplicationError(
                f"ESPN roster snapshots failed for {len(failed)} of {len(league_ids)} leagues: {', '.join(failed)}",
                non_retryable=True,
            )
        return len(league_ids)
