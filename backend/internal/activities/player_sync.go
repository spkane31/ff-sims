package activities

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"backend/internal/models"
	"backend/internal/playerstatus"
	"backend/internal/sleeper"
)

// bulkStatusStaleAfter is the longest expected gap between daily bulk status
// captures before the gap is reported as missing coverage.
const bulkStatusStaleAfter = 36 * time.Hour

// nflStateTimeout bounds the optional season/week lookup well inside the
// activity's 30-second heartbeat timeout.
const nflStateTimeout = 5 * time.Second

// PlayerSyncActivities holds dependencies for the daily full player database sync.
type PlayerSyncActivities struct {
	DB      *gorm.DB
	Sleeper *sleeper.Client
}

// FetchAndUpsertAllPlayers fetches the full Sleeper player database (~5MB) and bulk-upserts
// into sleeper_players. Heartbeats every 100 records so Temporal can detect worker crashes.
// It also snapshots each fantasy player's NFL team and injury status from the
// same response, so status collection never adds a second bulk fetch. Only one
// workflow run may fetch per UTC day; any other run that day reuses its capture.
func (a *PlayerSyncActivities) FetchAndUpsertAllPlayers(ctx context.Context) (PlayerSyncResult, error) {
	claim, claimed, err := a.claimBulkFetch(ctx)
	if err != nil {
		return PlayerSyncResult{}, err
	}
	if !claimed {
		return a.reuseBulkCapture(ctx, claim)
	}
	players, err := a.Sleeper.GetAllPlayers(ctx, "nfl")
	if err != nil {
		a.releaseBulkFetch(ctx, claim)
		return PlayerSyncResult{}, err
	}
	if err := a.DB.WithContext(ctx).Model(&claim).Update("fetched_at", time.Now().UTC()).Error; err != nil {
		activityLogger(ctx).Warn("could not record bulk player fetch", "date", claim.FetchDate, "error", err)
	}

	now := time.Now().UTC()
	batch := make([]models.SleeperPlayer, 0, 100)
	processed := 0

	for id, p := range players {
		batch = append(batch, models.SleeperPlayer{
			SleeperPlayerID: id,
			EspnID:          string(p.EspnID),
			YahooID:         string(p.YahooID),
			FullName:        p.FullName,
			Position:        p.Position,
			NflTeam:         p.Team,
			Age:             p.Age,
			YearsExp:        p.YearsExp,
			LastFetchedAt:   &now,
		})
		if len(batch) >= 100 {
			if err := a.upsertBatch(ctx, batch); err != nil {
				return PlayerSyncResult{PlayersUpserted: processed}, err
			}
			processed += len(batch)
			activity.RecordHeartbeat(ctx, processed)
			batch = batch[:0]
		}
	}
	if len(batch) > 0 {
		if err := a.upsertBatch(ctx, batch); err != nil {
			return PlayerSyncResult{PlayersUpserted: processed}, err
		}
		processed += len(batch)
	}

	status := a.snapshotStatus(ctx, players, now)
	return PlayerSyncResult{PlayersUpserted: processed, Status: status}, nil
}

// claimBulkFetch claims today's (UTC) bulk fetch for this workflow run. claimed
// is also true when this run already holds the claim, so a retry can recover
// from a crash or database failure. Otherwise it returns the other run's claim.
func (a *PlayerSyncActivities) claimBulkFetch(ctx context.Context) (claim models.SleeperBulkFetch, claimed bool, err error) {
	runID := ""
	if activity.IsActivity(ctx) {
		runID = activity.GetInfo(ctx).WorkflowExecution.RunID
	}
	now := time.Now().UTC()
	claim = models.SleeperBulkFetch{FetchDate: now.Format(time.DateOnly), RunID: runID, ClaimedAt: now}
	ins := a.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&claim)
	if ins.Error != nil {
		return claim, false, fmt.Errorf("claim bulk player fetch for %s: %w", claim.FetchDate, ins.Error)
	}
	if ins.RowsAffected > 0 {
		return claim, true, nil
	}
	var existing models.SleeperBulkFetch
	if err := a.DB.WithContext(ctx).Where("fetch_date = ?", claim.FetchDate).First(&existing).Error; err != nil {
		return claim, false, fmt.Errorf("load bulk player fetch claim for %s: %w", claim.FetchDate, err)
	}
	return existing, existing.RunID == runID, nil
}

// releaseBulkFetch gives up a claim whose fetch failed so a later run can try
// again today. It keeps the claim if an earlier attempt got a response. It
// ignores cancellation, which may be why the fetch failed.
func (a *PlayerSyncActivities) releaseBulkFetch(ctx context.Context, claim models.SleeperBulkFetch) {
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := a.DB.WithContext(dbCtx).
		Where("fetch_date = ? AND run_id = ? AND fetched_at IS NULL", claim.FetchDate, claim.RunID).
		Delete(&models.SleeperBulkFetch{}).Error; err != nil {
		activityLogger(ctx).Error("could not release bulk player fetch claim", "date", claim.FetchDate, "error", err)
	}
}

// reuseBulkCapture reports the capture taken under an existing claim instead
// of fetching again.
func (a *PlayerSyncActivities) reuseBulkCapture(ctx context.Context, claim models.SleeperBulkFetch) (PlayerSyncResult, error) {
	res := PlayerSyncResult{
		BulkFetchSkipped: fmt.Sprintf("bulk fetch for %s already claimed by run %s", claim.FetchDate, claim.RunID),
	}
	latest, err := playerstatus.LatestCapture(ctx, a.DB, playerstatus.SourcePlayersBulk, claim.ClaimedAt)
	if err != nil {
		return res, err
	}
	if latest == nil {
		res.Status.Warnings = []string{"no bulk status capture recorded for " + claim.FetchDate}
	} else {
		res.Status = playerstatus.Report{
			CaptureID:    latest.CaptureID,
			Source:       latest.Source,
			ObservedAt:   latest.ObservedAt.UTC(),
			Observations: latest.ObservationCount,
		}
	}
	activityLogger(ctx).Warn("bulk player fetch skipped", "reason", res.BulkFetchSkipped,
		"captureID", res.Status.CaptureID, "warnings", res.Status.Warnings)
	return res, nil
}

// snapshotStatus writes the availability snapshot for this bulk response. A
// failure is reported in the result instead of failing the activity: the
// player upsert above is already durable, and a Temporal retry would refetch
// Sleeper's bulk feed, which Sleeper asks clients to call at most once a day.
func (a *PlayerSyncActivities) snapshotStatus(ctx context.Context, players map[string]sleeper.Player, observedAt time.Time) playerstatus.Report {
	logger := activityLogger(ctx)
	c := playerstatus.Capture{
		ID:         fmt.Sprintf("%s:%d", playerstatus.SourcePlayersBulk, observedAt.UnixNano()),
		Source:     playerstatus.SourcePlayersBulk,
		ObservedAt: observedAt,
	}
	// The lookup is optional, but the client honors long Retry-After headers.
	// Without a limit it could outlast the heartbeat timeout, and the retry
	// would fetch the bulk feed again.
	heartbeat(ctx)
	var warnings []string
	stateCtx, cancel := context.WithTimeout(ctx, nflStateTimeout)
	state, err := a.Sleeper.GetNFLState(stateCtx)
	cancel()
	heartbeat(ctx)
	if err != nil {
		warnings = append(warnings, "observed season/week unknown: "+err.Error())
	} else {
		c.Season, c.Week = state.Season, state.Week
		if c.Season == "" {
			warnings = append(warnings, "observed season/week unknown: NFL state returned no season")
		}
	}

	tracked, err := playerstatus.TrackedPlayers(ctx, a.DB)
	if err != nil {
		warnings = append(warnings, "players leaving coverage not recorded: "+err.Error())
	}
	heartbeat(ctx)

	report, err := playerstatus.Write(ctx, a.DB, c, playerstatus.FromBulkPlayers(players, tracked), nil, bulkStatusStaleAfter)
	report.Warnings = append(warnings, report.Warnings...)
	if err != nil {
		report.WriteError = err.Error()
		logger.Error("player status snapshot write failed",
			"captureID", c.ID, "source", c.Source, "error", err)
		return report
	}

	keyvals := []interface{}{
		"captureID", report.CaptureID,
		"source", report.Source,
		"season", c.Season,
		"week", c.Week,
		"observations", report.Observations,
		"applicabilityUnknown", report.ApplicabilityUnknown,
		"conflictingDuplicates", report.ConflictingDuplicates,
		"stale", report.Stale,
		"warnings", report.Warnings,
	}
	if report.PreviousCaptureAt != nil {
		keyvals = append(keyvals, "previousCaptureAge", observedAt.Sub(*report.PreviousCaptureAt).String())
	}
	if report.Stale || report.Observations == 0 || len(report.Warnings) > 0 {
		logger.Warn("player status snapshot has coverage gaps", keyvals...)
	} else {
		logger.Info("player status snapshot written", keyvals...)
	}
	return report
}

// heartbeat records a heartbeat when called inside an activity; direct unit
// tests have no activity to report to.
func heartbeat(ctx context.Context) {
	if activity.IsActivity(ctx) {
		activity.RecordHeartbeat(ctx)
	}
}

// activityLogger returns Temporal's activity logger, or the default slog
// logger when called outside an activity (direct unit tests).
func activityLogger(ctx context.Context) log.Logger {
	if activity.IsActivity(ctx) {
		return activity.GetLogger(ctx)
	}
	return slog.Default()
}

func (a *PlayerSyncActivities) upsertBatch(ctx context.Context, batch []models.SleeperPlayer) error {
	return a.DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "sleeper_player_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"espn_id", "yahoo_id", "full_name", "position", "nfl_team",
			"age", "years_exp", "last_fetched_at",
		}),
	}).Create(&batch).Error
}
