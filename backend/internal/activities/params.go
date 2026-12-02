package activities

import (
	"time"

	"backend/internal/models"
	"backend/internal/playerstatus"
)

type ClaimLeaguesForDraftsParams struct {
	BatchSize int
}

// DraftSyncConfig is read from env by GetDraftSyncConfig so the dispatcher
// workflow (which cannot read env deterministically) can be tuned without a
// redeploy of workflow code.
type DraftSyncConfig struct {
	ParallelBatches int // DRAFT_SYNC_PARALLEL_BATCHES, default 2
	BatchSize       int // DRAFT_SYNC_BATCH_SIZE, default 100
	Concurrency     int // DRAFT_SYNC_LEAGUE_CONCURRENCY, default 8
}

type SyncLeagueDraftsBatchParams struct {
	LeagueIDs   []string
	Concurrency int
}

// SyncBatchResult summarizes one batch activity execution. Failed leagues keep
// their claim and re-enter the queue when it expires.
type SyncBatchResult struct {
	Processed int
	Failed    int
}

type FetchWeekStatsParams struct {
	Season string
	Week   int
}

type GetFinalizedWeeksParams struct {
	Season string
}

type ComputeSegmentSeasonADPParams struct {
	Segment models.ADPSegment
	Season  string
}

// ScavengerConfig is read from env by GetScavengerConfig so the dispatcher
// workflow (which cannot read env deterministically) can be tuned without a
// redeploy of workflow code.
type ScavengerConfig struct {
	LeagueBatchSize  int  // SCAVENGER_LEAGUE_BATCH_SIZE, default 500
	TxnBatchSize     int  // SCAVENGER_TXN_BATCH_SIZE, default 5000
	DraftBatchSize   int  // SCAVENGER_DRAFT_BATCH_SIZE, default 200 (drafts per batch; each draft's picks are copied alongside it)
	MaxBatchesPerRun int  // SCAVENGER_MAX_BATCHES_PER_RUN, default 50
	RetentionDays    int  // SCAVENGER_RETENTION_DAYS, default 30 — cloud rows older than this are purge candidates
	PurgeEnabled     bool // SCAVENGER_PURGE_ENABLED, default true — kill-switch; purge activities only run when true
}

// ReplicateBatchParams is shared by all four Replicate*Batch activities —
// they differ only in which stream/table they read and write.
type ReplicateBatchParams struct {
	BatchSize int
}

// ReplicateBatchResult reports one batch's outcome. Drained means fewer than
// BatchSize rows were found — the stream is caught up for this run.
type ReplicateBatchResult struct {
	Replicated int
	Drained    bool
}

// ScavengerReport summarizes one archive-sync run.
type ScavengerReport struct {
	LeaguesReplicated      int
	TransactionsReplicated int
	DraftHeadersReplicated int
	DraftPicksReplicated   int
	TransactionsPurged     int
	TransactionsUnverified int
	DraftsPurged           int
	DraftsUnverified       int
}

// PurgeBatchParams is shared by PurgeTransactionsBatch and PurgeDraftsBatch —
// they differ only in which table(s) and verification rule they use.
type PurgeBatchParams struct {
	BatchSize     int
	RetentionDays int
}

// PurgeBatchResult reports one purge batch's outcome. Purged counts rows
// actually deleted from cloud. Unverified counts candidates left in place
// because they couldn't be confirmed present (and, for drafts, pick-count
// matched) in the archive yet — they are retried by the next batch/run.
// Drained means fewer than BatchSize purge candidates were found past the
// retention cutoff — this data type is caught up for this run.
type PurgeBatchResult struct {
	Purged     int
	Unverified int
	Drained    bool
}

// PlayerSyncResult reports how many players FetchAndUpsertAllPlayers upserted
// and the status snapshot taken from the same bulk response.
type PlayerSyncResult struct {
	PlayersUpserted int
	Status          playerstatus.Report

	// BulkFetchSkipped says why no bulk fetch was made. It is empty when one
	// was. When set, Status describes today's existing capture, if any.
	BulkFetchSkipped string
}

// PlayerIdentitySyncResult reports SyncPlayerIdentities' outcome. Conflicts
// counts sleeper_players rows it declined to resolve automatically —
// genuinely ambiguous cases (not explained by Sleeper's own
// duplicatePlayerFullName marker) with no code-level fix available.
// ConflictDetails is one human-readable line per conflict, carried all the
// way up into PlayerSyncReport so they're visible directly in the
// workflow's own result rather than requiring someone to dig through
// activity failure history.
type PlayerIdentitySyncResult struct {
	Scanned         int
	Linked          int
	Created         int
	Promoted        int
	Merged          int
	Deferred        int
	Conflicts       int
	ConflictDetails []string
}

// WeekStatsResult reports how many player rows FetchWeekStats upserted for one
// week, and whether Sleeper considers that week finalized.
type WeekStatsResult struct {
	PlayersUpserted int
	Finalized       bool
}

// ADPRollupResult reports how many player rows ComputeSegmentSeasonADP
// upserted for one (segment, season) pair.
type ADPRollupResult struct {
	PlayersUpserted int
}

// LastRegularSeasonWeek is the final NFL regular-season week projections are
// captured for.
const LastRegularSeasonWeek = 18

// CaptureProjectionsParams identifies one projection pull. CaptureKey must be
// stable across retries of the same workflow step (e.g. run ID plus week) so
// a retried activity publishes at most one capture. CurrentWeek is the NFL
// week in progress per Sleeper; a later Week is a forward capture, and only a
// current-week pull records player status observations.
type CaptureProjectionsParams struct {
	CaptureKey    string
	Season        string
	Week          int
	CurrentWeek   int
	Trigger       string
	WindowKickoff *time.Time
}

// ProjectionCaptureResult summarizes one capture attempt.
type ProjectionCaptureResult struct {
	Season             string
	Week               int
	Trigger            string
	CaptureID          int64
	CapturedAt         time.Time
	Skipped            bool
	SkipReason         string
	Idempotent         bool
	WeekPhase          string
	ReplayEligible     *bool
	ReplayNote         string
	SourceRows         int
	Rows               int
	MetadataOnlyRows   int
	StatusObservations int
	CompanyCounts      map[string]int
	MissingCompanies   []string

	// Status reports the observations written with a current-week capture.
	Status playerstatus.Report
}

// KickoffWindow is one distinct verified kickoff time in a week.
type KickoffWindow struct {
	Season    string
	Week      int
	KickoffAt time.Time `gorm:"column:kickoff_at"`
}

// MissedWindow is a past window with the games (and the company, when one is
// required) that had no replay-eligible pregame forecast.
type MissedWindow struct {
	KickoffWindow
	Games []string
}

type ProjectionHealthParams struct {
	Season string
	Weeks  []int
}

// ProjectionHealth reports missed pregame windows and capture freshness.
type ProjectionHealth struct {
	MissedWindows  []MissedWindow
	LastCaptureAt  *time.Time
	LastCaptureAge time.Duration
}
