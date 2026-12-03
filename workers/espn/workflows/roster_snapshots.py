from dataclasses import dataclass
from datetime import timedelta

from temporalio import workflow

with workflow.unsafe.imports_passed_through():
    from activities.roster_snapshots import (
        RosterSnapshotRequest,
        RosterSnapshotResult,
        capture_roster_snapshot,
    )
    from workflows.retry import DB_WRITE_RETRY


@dataclass
class RosterSnapshotParams:
    league_id: int
    season: int


@workflow.defn
class ESPNRosterSnapshotWorkflow:
    @workflow.run
    async def run(self, params: RosterSnapshotParams) -> RosterSnapshotResult:
        return await workflow.execute_activity(
            capture_roster_snapshot,
            RosterSnapshotRequest(
                league_id=params.league_id,
                season=params.season,
                capture_key=workflow.info().first_execution_run_id,
            ),
            start_to_close_timeout=timedelta(minutes=2),
            retry_policy=DB_WRITE_RETRY,
        )
