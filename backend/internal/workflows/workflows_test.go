package workflows_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"backend/internal/activities"
	"backend/internal/models"
	"backend/internal/playerstatus"
	"backend/internal/workflows"
)

// ---- DraftSyncDispatcher ----

func TestDraftSyncDispatcher_DrainsUntilShortClaim(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	dfa := &activities.DataFetchActivities{}
	cfg := activities.DraftSyncConfig{ParallelBatches: 2, BatchSize: 2, Concurrency: 4}
	env.OnActivity(dfa.GetDraftSyncConfig, mock.Anything).Return(cfg, nil)

	full := []string{"a", "b"}
	short := []string{"c"}
	// First claim full, second claim short -> dispatcher must stop claiming after the short one.
	env.OnActivity(dfa.ClaimLeaguesForDrafts, mock.Anything, activities.ClaimLeaguesForDraftsParams{BatchSize: 2}).
		Return(full, nil).Once()
	env.OnActivity(dfa.ClaimLeaguesForDrafts, mock.Anything, activities.ClaimLeaguesForDraftsParams{BatchSize: 2}).
		Return(short, nil).Once()

	env.OnActivity(dfa.SyncLeagueDraftsBatch, mock.Anything, activities.SyncLeagueDraftsBatchParams{LeagueIDs: full, Concurrency: 4}).
		Return(activities.SyncBatchResult{Processed: 2}, nil).Once()
	env.OnActivity(dfa.SyncLeagueDraftsBatch, mock.Anything, activities.SyncLeagueDraftsBatchParams{LeagueIDs: short, Concurrency: 4}).
		Return(activities.SyncBatchResult{Processed: 1, Failed: 1}, nil).Once()

	env.ExecuteWorkflow(workflows.DraftSyncDispatcher)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var report workflows.DraftSyncReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, workflows.DraftSyncReport{LeaguesProcessed: 3, LeaguesFailed: 1}, report)
	env.AssertExpectations(t)
}

func TestDraftSyncDispatcher_EmptyClaimStopsImmediately(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	dfa := &activities.DataFetchActivities{}
	env.OnActivity(dfa.GetDraftSyncConfig, mock.Anything).
		Return(activities.DraftSyncConfig{ParallelBatches: 4, BatchSize: 250, Concurrency: 12}, nil)
	env.OnActivity(dfa.ClaimLeaguesForDrafts, mock.Anything, activities.ClaimLeaguesForDraftsParams{BatchSize: 250}).
		Return([]string{}, nil).Once()

	env.ExecuteWorkflow(workflows.DraftSyncDispatcher)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var report workflows.DraftSyncReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, workflows.DraftSyncReport{}, report)
	env.AssertExpectations(t)
}

func TestDraftSyncDispatcher_BatchFailureDoesNotFailRun(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	dfa := &activities.DataFetchActivities{}
	env.OnActivity(dfa.GetDraftSyncConfig, mock.Anything).
		Return(activities.DraftSyncConfig{ParallelBatches: 1, BatchSize: 2, Concurrency: 4}, nil)
	env.OnActivity(dfa.ClaimLeaguesForDrafts, mock.Anything, mock.Anything).Return([]string{"a"}, nil).Once()
	// Non-retryable so the mock's .Once() isn't consumed by activity retries
	// (batchActivityOptions allows 3 attempts).
	env.OnActivity(dfa.SyncLeagueDraftsBatch, mock.Anything, mock.Anything).
		Return(activities.SyncBatchResult{}, temporal.NewNonRetryableApplicationError("boom", "test", nil)).Once()

	env.ExecuteWorkflow(workflows.DraftSyncDispatcher)

	require.True(t, env.IsWorkflowCompleted())
	// Failed batches are logged; the leagues' claims expire and re-queue.
	require.NoError(t, env.GetWorkflowError())
	var report workflows.DraftSyncReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, workflows.DraftSyncReport{}, report)
	env.AssertExpectations(t)
}

// ---- PlayerDatabaseSyncWorkflow ----

func TestPlayerSync_CallsFetchAndUpsert(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	psa := &activities.PlayerSyncActivities{}
	env.OnActivity(psa.FetchAndUpsertAllPlayers, mock.Anything).Return(activities.PlayerSyncResult{PlayersUpserted: 42}, nil)
	env.OnActivity(psa.SyncPlayerIdentities, mock.Anything).
		Return(activities.PlayerIdentitySyncResult{Scanned: 10, Linked: 3, Created: 7}, nil)

	env.ExecuteWorkflow(workflows.PlayerDatabaseSyncWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var report workflows.PlayerSyncReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, workflows.PlayerSyncReport{
		PlayersUpserted:   42,
		IdentitiesScanned: 10,
		IdentitiesLinked:  3,
		IdentitiesCreated: 7,
	}, report)
	env.AssertExpectations(t)
}

// Status snapshot gaps (stale capture, write failure) are reported in the
// workflow result without failing the sync.
func TestPlayerSync_StatusSnapshotSurfacedInReport(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	prev := time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC)
	status := playerstatus.Report{
		CaptureID:         "sleeper_players_bulk:1",
		Source:            playerstatus.SourcePlayersBulk,
		ObservedAt:        prev.Add(96 * time.Hour),
		PreviousCaptureAt: &prev,
		Stale:             true,
		WriteError:        "insert observations: connection reset",
	}
	psa := &activities.PlayerSyncActivities{}
	env.OnActivity(psa.FetchAndUpsertAllPlayers, mock.Anything).
		Return(activities.PlayerSyncResult{PlayersUpserted: 42, Status: status, BulkFetchSkipped: "claimed"}, nil)
	env.OnActivity(psa.SyncPlayerIdentities, mock.Anything).
		Return(activities.PlayerIdentitySyncResult{}, nil)

	env.ExecuteWorkflow(workflows.PlayerDatabaseSyncWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var report workflows.PlayerSyncReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, status.CaptureID, report.Status.CaptureID)
	require.True(t, report.Status.Stale)
	require.True(t, prev.Equal(*report.Status.PreviousCaptureAt))
	require.Equal(t, status.WriteError, report.Status.WriteError)
	require.Equal(t, "claimed", report.BulkFetchSkipped)
}

// SyncPlayerIdentities reports conflicts as data in its result, not as an
// activity error (see its doc comment) — a handful of these can be
// permanently-ambiguous Sleeper duplicate-ID rows with no code-level fix
// available, so failing this workflow every single day forever over them
// isn't useful. The workflow must still succeed and carry the details
// through into its own result, so they're easy to find directly rather than
// requiring a dig through activity failure history.
func TestPlayerSync_IdentityConflictsSurfacedInReportNotAsFailure(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	conflictDetail := `sleeper_player_id=abc: espn_id=1 players.id=2 already linked to a different sleeper_id="xyz"`
	psa := &activities.PlayerSyncActivities{}
	env.OnActivity(psa.FetchAndUpsertAllPlayers, mock.Anything).Return(activities.PlayerSyncResult{PlayersUpserted: 42}, nil)
	env.OnActivity(psa.SyncPlayerIdentities, mock.Anything).
		Return(activities.PlayerIdentitySyncResult{
			Scanned: 10, Linked: 3, Created: 6,
			Conflicts:       1,
			ConflictDetails: []string{conflictDetail},
		}, nil)

	env.ExecuteWorkflow(workflows.PlayerDatabaseSyncWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var report workflows.PlayerSyncReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, workflows.PlayerSyncReport{
		PlayersUpserted:         42,
		IdentitiesScanned:       10,
		IdentitiesLinked:        3,
		IdentitiesCreated:       6,
		IdentitiesConflicts:     1,
		IdentityConflictDetails: []string{conflictDetail},
	}, report)
	env.AssertExpectations(t)
}

// A genuine unexpected activity failure (DB connectivity, etc. — not a data
// conflict, which SyncPlayerIdentities never returns as an error) must still
// fail the workflow, matching how FetchAndUpsertAllPlayers' failure is
// handled.
func TestPlayerSync_GenuineActivityErrorStillFailsWorkflow(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	psa := &activities.PlayerSyncActivities{}
	env.OnActivity(psa.FetchAndUpsertAllPlayers, mock.Anything).Return(activities.PlayerSyncResult{PlayersUpserted: 42}, nil)
	env.OnActivity(psa.SyncPlayerIdentities, mock.Anything).
		Return(activities.PlayerIdentitySyncResult{}, errors.New("player identity sync: fetch sleeper_players after \"\": connection refused"))

	env.ExecuteWorkflow(workflows.PlayerDatabaseSyncWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	err := env.GetWorkflowError()
	require.Error(t, err)
	require.Contains(t, err.Error(), "connection refused")
}

// ---- SyncWeekStats ----

func TestSyncWeekStats_SkipsFinalizedWeeks(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	wsa := &activities.WeekStatsActivities{}
	// Weeks 1 and 2 already finalized — only weeks 3-18 should be fetched.
	env.OnActivity(wsa.GetFinalizedWeeks, mock.Anything, activities.GetFinalizedWeeksParams{Season: "2025"}).
		Return([]int{1, 2}, nil)
	for week := 3; week <= 18; week++ {
		env.OnActivity(wsa.FetchWeekStats, mock.Anything, activities.FetchWeekStatsParams{Season: "2025", Week: week}).
			Return(activities.WeekStatsResult{PlayersUpserted: 1}, nil)
	}

	env.ExecuteWorkflow(workflows.SyncWeekStats, workflows.SyncWeekStatsParams{Season: "2025"})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var report workflows.WeekStatsReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, workflows.WeekStatsReport{WeeksFetched: 16, PlayersUpserted: 16}, report)
	env.AssertExpectations(t)
}

func TestSyncWeekStats_AllWeeksFinalized_NoFetchCalls(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	allWeeks := make([]int, 0, 18)
	for w := 1; w <= 18; w++ {
		allWeeks = append(allWeeks, w)
	}

	wsa := &activities.WeekStatsActivities{}
	env.OnActivity(wsa.GetFinalizedWeeks, mock.Anything, activities.GetFinalizedWeeksParams{Season: "2025"}).
		Return(allWeeks, nil)

	env.ExecuteWorkflow(workflows.SyncWeekStats, workflows.SyncWeekStatsParams{Season: "2025"})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var report workflows.WeekStatsReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, workflows.WeekStatsReport{}, report)
	env.AssertExpectations(t)
}

// ---- WeekStatsSyncDispatcher ----

func TestWeekStatsSyncDispatcher_ResolvesSeasonAndSyncs(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	wsa := &activities.WeekStatsActivities{}
	env.OnActivity(wsa.GetCurrentSeason, mock.Anything).Return("2025", nil)
	env.OnActivity(wsa.GetFinalizedWeeks, mock.Anything, activities.GetFinalizedWeeksParams{Season: "2025"}).
		Return([]int{}, nil)
	for week := 1; week <= 18; week++ {
		env.OnActivity(wsa.FetchWeekStats, mock.Anything, activities.FetchWeekStatsParams{Season: "2025", Week: week}).
			Return(activities.WeekStatsResult{PlayersUpserted: 1}, nil)
	}

	env.ExecuteWorkflow(workflows.WeekStatsSyncDispatcher)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var report workflows.WeekStatsReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, workflows.WeekStatsReport{WeeksFetched: 18, PlayersUpserted: 18}, report)
	env.AssertExpectations(t)
}

// ---- ADPRollupDispatcher ----

func TestADPRollupDispatcher_SpawnsChildPerSeasonSegment(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	ara := &activities.ADPRollupActivities{}
	env.OnActivity(ara.ListADPSeasons, mock.Anything).Return([]string{"2024"}, nil)

	env.RegisterWorkflow(workflows.SegmentSeasonADPRollupWorkflow)
	segments := models.AllADPSegments()
	if len(segments) != 24 {
		t.Fatalf("expected 24 segments, got %d", len(segments))
	}
	for _, seg := range segments {
		env.OnWorkflow(workflows.SegmentSeasonADPRollupWorkflow, mock.Anything, workflows.SegmentSeasonADPParams{
			Segment: seg,
			Season:  "2024",
		}).Return(workflows.SegmentADPReport{}, nil)
	}

	env.ExecuteWorkflow(workflows.ADPRollupDispatcher)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var report workflows.ADPRollupDispatchReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, workflows.ADPRollupDispatchReport{SegmentsScheduled: 24}, report)
	env.AssertExpectations(t)
}

func TestADPRollupDispatcher_ChildWorkflowIDIsDeterministic(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	ara := &activities.ADPRollupActivities{}
	env.OnActivity(ara.ListADPSeasons, mock.Anything).Return([]string{"2024"}, nil)

	env.RegisterWorkflow(workflows.SegmentSeasonADPRollupWorkflow)

	seenIDs := make(map[string]bool)
	for _, seg := range models.AllADPSegments() {
		env.OnActivity(ara.ComputeSegmentSeasonADP, mock.MatchedBy(func(ctx context.Context) bool {
			seenIDs[activity.GetInfo(ctx).WorkflowExecution.ID] = true
			return true
		}), activities.ComputeSegmentSeasonADPParams{Segment: seg, Season: "2024"}).Return(activities.ADPRollupResult{}, nil)
	}

	env.ExecuteWorkflow(workflows.ADPRollupDispatcher)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	for _, seg := range models.AllADPSegments() {
		wantID := "2024-" + seg.Key()
		require.True(t, seenIDs[wantID], "expected child workflow ID %q to have been used", wantID)
	}
}

func TestADPRollupDispatcher_NoSeasons_NoChildren(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	ara := &activities.ADPRollupActivities{}
	env.OnActivity(ara.ListADPSeasons, mock.Anything).Return([]string{}, nil)

	env.ExecuteWorkflow(workflows.ADPRollupDispatcher)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var report workflows.ADPRollupDispatchReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, workflows.ADPRollupDispatchReport{}, report)
}

// ---- SegmentSeasonADPRollupWorkflow ----

func TestSegmentSeasonADPRollupWorkflow_CallsComputeActivity(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	seg := models.ADPSegment{LeagueSize: "12", ScoringFormat: "ppr", Superflex: true}
	ara := &activities.ADPRollupActivities{}
	env.OnActivity(ara.ComputeSegmentSeasonADP, mock.Anything, activities.ComputeSegmentSeasonADPParams{
		Segment: seg,
		Season:  "2024",
	}).Return(activities.ADPRollupResult{PlayersUpserted: 5}, nil)

	env.ExecuteWorkflow(workflows.SegmentSeasonADPRollupWorkflow, workflows.SegmentSeasonADPParams{
		Segment: seg,
		Season:  "2024",
	})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var report workflows.SegmentADPReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, workflows.SegmentADPReport{PlayersUpserted: 5}, report)
	env.AssertExpectations(t)
}

func TestSegmentSeasonADPRollupWorkflow_ActivityFailure_WorkflowStillSucceeds(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	seg := models.ADPSegment{LeagueSize: "12", ScoringFormat: "ppr", Superflex: true}
	ara := &activities.ADPRollupActivities{}
	env.OnActivity(ara.ComputeSegmentSeasonADP, mock.Anything, activities.ComputeSegmentSeasonADPParams{
		Segment: seg,
		Season:  "2024",
	}).Return(activities.ADPRollupResult{}, temporal.NewApplicationError("db error", "DB_ERROR", nil))

	env.ExecuteWorkflow(workflows.SegmentSeasonADPRollupWorkflow, workflows.SegmentSeasonADPParams{
		Segment: seg,
		Season:  "2024",
	})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError()) // logged and swallowed, not propagated
	var report workflows.SegmentADPReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, workflows.SegmentADPReport{}, report)
	env.AssertExpectations(t)
}

// ---- ArchiveBackfillWorkflow ----

func TestArchiveBackfillWorkflow_CompletesWhenAllStreamsDrainWithinOneExecution(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	sa := &activities.ScavengerActivities{}
	cfg := activities.ScavengerConfig{LeagueBatchSize: 500, TxnBatchSize: 5000, DraftBatchSize: 200, MaxBatchesPerRun: 50}
	env.OnActivity(sa.GetScavengerConfig, mock.Anything).Return(cfg, nil)
	env.OnActivity(sa.ReplicateLeaguesBatch, mock.Anything, mock.Anything).
		Return(activities.ReplicateBatchResult{Replicated: 3, Drained: true}, nil).Once()
	env.OnActivity(sa.ReplicateTransactionsBatch, mock.Anything, mock.Anything).
		Return(activities.ReplicateBatchResult{Replicated: 10, Drained: true}, nil).Once()
	env.OnActivity(sa.ReplicateDraftHeadersBatch, mock.Anything, mock.Anything).
		Return(activities.ReplicateBatchResult{Replicated: 2, Drained: true}, nil).Once()
	env.OnActivity(sa.ReplicateDraftPicksBatch, mock.Anything, mock.Anything).
		Return(activities.ReplicateBatchResult{Replicated: 1, Drained: true}, nil).Once()

	env.ExecuteWorkflow(workflows.ArchiveBackfillWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var report workflows.BackfillReport
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Equal(t, workflows.BackfillReport{
		LeaguesReplicated: 3, TransactionsReplicated: 10, DraftHeadersReplicated: 2, DraftPicksReplicated: 1,
	}, report)
	env.AssertExpectations(t)
}

func TestArchiveBackfillWorkflow_ContinuesAsNewWhenAStreamHitsTheBatchCap(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	sa := &activities.ScavengerActivities{}
	cfg := activities.ScavengerConfig{LeagueBatchSize: 500, TxnBatchSize: 5000, DraftBatchSize: 200, MaxBatchesPerRun: 50}
	env.OnActivity(sa.GetScavengerConfig, mock.Anything).Return(cfg, nil)
	env.OnActivity(sa.ReplicateLeaguesBatch, mock.Anything, mock.Anything).
		Return(activities.ReplicateBatchResult{Drained: true}, nil).Once()
	// Transactions never reports Drained within this execution — the "huge
	// backlog" case that must trigger ContinueAsNew.
	env.OnActivity(sa.ReplicateTransactionsBatch, mock.Anything, mock.Anything).
		Return(activities.ReplicateBatchResult{Replicated: 1, Drained: false}, nil)
	env.OnActivity(sa.ReplicateDraftHeadersBatch, mock.Anything, mock.Anything).
		Return(activities.ReplicateBatchResult{Drained: true}, nil).Once()
	env.OnActivity(sa.ReplicateDraftPicksBatch, mock.Anything, mock.Anything).
		Return(activities.ReplicateBatchResult{Drained: true}, nil).Once()

	env.ExecuteWorkflow(workflows.ArchiveBackfillWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.True(t, workflow.IsContinueAsNewError(env.GetWorkflowError()))
	env.AssertExpectations(t)
}

func TestArchiveBackfillWorkflow_StreamFailureFailsTheExecution(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	sa := &activities.ScavengerActivities{}
	cfg := activities.ScavengerConfig{LeagueBatchSize: 500, TxnBatchSize: 5000, DraftBatchSize: 200, MaxBatchesPerRun: 50}
	env.OnActivity(sa.GetScavengerConfig, mock.Anything).Return(cfg, nil)
	// Non-retryable so the mock isn't consumed by activity retries
	// (defaultActivityOptions allows 3 attempts).
	env.OnActivity(sa.ReplicateLeaguesBatch, mock.Anything, mock.Anything).
		Return(activities.ReplicateBatchResult{}, temporal.NewNonRetryableApplicationError("boom", "test", nil))

	env.ExecuteWorkflow(workflows.ArchiveBackfillWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.Error(t, env.GetWorkflowError())
	require.False(t, workflow.IsContinueAsNewError(env.GetWorkflowError()))
}
