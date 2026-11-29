package workflows

import (
	"fmt"
	"strings"
	"time"

	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"backend/internal/activities"
	"backend/internal/models"
	"backend/internal/sleeper"
)

// TaskQueueProjections serves Sleeper projection capture workflows.
const TaskQueueProjections = "sleeper-projections"

// ProjectionSweepReport is returned by ProjectionDailySweep.
type ProjectionSweepReport struct {
	Season         string
	CurrentWeek    int
	Captures       []activities.ProjectionCaptureResult
	FailedWeeks    []string
	MissedWindows  []activities.MissedWindow
	LastCaptureAge time.Duration
	Pruned         int64
}

// ProjectionDailySweep captures projections for the current and every
// remaining regular-season week through Week 18, skipping weeks whose final
// verified kickoff has passed (e.g. when Sleeper still reports last week on a
// Tuesday). It then reports pregame windows missed in the current and previous
// week, the age of the last capture, and prunes old captures. Every week is
// attempted; the workflow fails after the sweep if any week failed.
func ProjectionDailySweep(ctx workflow.Context) (ProjectionSweepReport, error) {
	pa := &activities.ProjectionActivities{}
	actCtx := workflow.WithActivityOptions(ctx, defaultActivityOptions)
	logger := workflow.GetLogger(ctx)

	var report ProjectionSweepReport
	season, current, ok, err := resolveProjectionWeek(ctx, actCtx)
	if err != nil {
		return report, err
	}
	report.Season, report.CurrentWeek = season, current
	if !ok {
		logger.Info("projection sweep skipped outside regular season", "season", season)
		return report, nil
	}

	runID := workflow.GetInfo(ctx).WorkflowExecution.RunID
	for week := current; week <= activities.LastRegularSeasonWeek; week++ {
		var res activities.ProjectionCaptureResult
		err := workflow.ExecuteActivity(actCtx, pa.CaptureProjections, activities.CaptureProjectionsParams{
			CaptureKey:  fmt.Sprintf("%s:%s:%d", runID, season, week),
			Season:      season,
			Week:        week,
			CurrentWeek: current,
			Trigger:     models.ProjectionTriggerDailySweep,
		}).Get(ctx, &res)
		if err != nil {
			logger.Error("projection capture failed", "season", season, "week", week, "error", err)
			report.FailedWeeks = append(report.FailedWeeks, fmt.Sprintf("%d: %v", week, err))
			continue
		}
		logCapture(logger, res)
		report.Captures = append(report.Captures, res)
	}

	weeks := []int{current}
	if current > 1 {
		weeks = append(weeks, current-1)
	}
	var health activities.ProjectionHealth
	if err := workflow.ExecuteActivity(actCtx, pa.ReportProjectionHealth, activities.ProjectionHealthParams{Season: season, Weeks: weeks}).Get(ctx, &health); err != nil {
		return report, err
	}
	report.MissedWindows = health.MissedWindows
	report.LastCaptureAge = health.LastCaptureAge
	for _, w := range health.MissedWindows {
		logger.Warn("missed pregame projection window", "season", w.Season, "week", w.Week, "kickoff", w.KickoffAt, "games", w.Games)
	}
	logger.Info("projection sweep health", "missed_windows", len(health.MissedWindows), "last_capture_age", health.LastCaptureAge)

	if err := workflow.ExecuteActivity(actCtx, pa.PruneProjectionCaptures).Get(ctx, &report.Pruned); err != nil {
		return report, err
	}

	if len(report.FailedWeeks) > 0 {
		return report, temporal.NewApplicationError(
			"projection capture failed for weeks: "+strings.Join(report.FailedWeeks, "; "),
			"ProjectionCaptureFailed", report)
	}
	return report, nil
}

// PregameCaptureReport is returned by ProjectionPregameCapture.
type PregameCaptureReport struct {
	Captures      []activities.ProjectionCaptureResult
	FailedWindows []string
}

// ProjectionPregameCapture runs every five minutes and captures each window
// that is due: within 60 minutes of kickoff and not yet covered. It never
// waits for a window. Workers pin executions to their build and a deploy stops
// the old build, so a run sleeping toward kickoff would be stranded; here the
// next run, on whichever build is current, finds the window still due.
func ProjectionPregameCapture(ctx workflow.Context) (PregameCaptureReport, error) {
	pa := &activities.ProjectionActivities{}
	opts := defaultActivityOptions
	opts.StartToCloseTimeout = 5 * time.Minute
	actCtx := workflow.WithActivityOptions(ctx, opts)
	logger := workflow.GetLogger(ctx)

	var report PregameCaptureReport
	var windows []activities.KickoffWindow
	if err := workflow.ExecuteActivity(actCtx, pa.ListDueKickoffWindows).Get(ctx, &windows); err != nil {
		return report, err
	}
	runID := workflow.GetInfo(ctx).WorkflowExecution.RunID
	for _, w := range windows {
		kickoff := w.KickoffAt.UTC()
		var res activities.ProjectionCaptureResult
		err := workflow.ExecuteActivity(actCtx, pa.CaptureProjections, activities.CaptureProjectionsParams{
			CaptureKey:    fmt.Sprintf("%s:%d", runID, kickoff.Unix()),
			Season:        w.Season,
			Week:          w.Week,
			CurrentWeek:   w.Week,
			Trigger:       models.ProjectionTriggerPregame,
			WindowKickoff: &kickoff,
		}).Get(ctx, &res)
		if err != nil {
			logger.Error("pregame projection capture failed", "season", w.Season, "week", w.Week, "kickoff", kickoff, "error", err)
			report.FailedWindows = append(report.FailedWindows, fmt.Sprintf("%s: %v", kickoff.Format(time.RFC3339), err))
			continue
		}
		logCapture(logger, res)
		report.Captures = append(report.Captures, res)
	}
	if len(report.FailedWindows) > 0 {
		return report, temporal.NewApplicationError(
			"pregame projection capture failed for windows: "+strings.Join(report.FailedWindows, "; "),
			"ProjectionCaptureFailed", report)
	}
	return report, nil
}

// ManualCaptureParams selects the week for ProjectionManualCapture. Empty
// Season or zero Week default to Sleeper's current NFL state.
type ManualCaptureParams struct {
	Season string
	Week   int
}

// ProjectionManualCapture is the operator entry point, started with
// `temporal workflow start --task-queue sleeper-projections --type
// ProjectionManualCapture`. It records a present-time observation under the
// same kickoff cutoffs as scheduled captures.
func ProjectionManualCapture(ctx workflow.Context, params ManualCaptureParams) (activities.ProjectionCaptureResult, error) {
	pa := &activities.ProjectionActivities{}
	actCtx := workflow.WithActivityOptions(ctx, defaultActivityOptions)

	season, current, ok, err := resolveProjectionWeek(ctx, actCtx)
	if err != nil {
		return activities.ProjectionCaptureResult{}, err
	}
	switch {
	case params.Season != "" && params.Season < season:
		// Every week of a past season has been reached.
		season, current = params.Season, activities.LastRegularSeasonWeek+1
	case params.Season != "" && params.Season > season:
		// Every week of a later season is a forward capture.
		season, current = params.Season, 0
	case !ok:
		current = 1
	}
	week := params.Week
	if week == 0 {
		week = current
	}

	var res activities.ProjectionCaptureResult
	err = workflow.ExecuteActivity(actCtx, pa.CaptureProjections, activities.CaptureProjectionsParams{
		CaptureKey:  workflow.GetInfo(ctx).WorkflowExecution.RunID,
		Season:      season,
		Week:        week,
		CurrentWeek: current,
		Trigger:     models.ProjectionTriggerManual,
	}).Get(ctx, &res)
	if err != nil {
		return res, err
	}
	logCapture(workflow.GetLogger(ctx), res)
	return res, nil
}

// resolveProjectionWeek returns the season and first week to capture. During
// the preseason it starts at Week 1; outside the preseason and regular season
// ok is false.
func resolveProjectionWeek(ctx, actCtx workflow.Context) (string, int, bool, error) {
	pa := &activities.ProjectionActivities{}
	var state sleeper.NFLState
	if err := workflow.ExecuteActivity(actCtx, pa.GetProjectionNFLState).Get(ctx, &state); err != nil {
		return "", 0, false, err
	}
	switch state.SeasonType {
	case "regular":
		week := max(state.Week, 1)
		return state.Season, week, week <= activities.LastRegularSeasonWeek, nil
	case "pre":
		return state.Season, 1, true, nil
	default:
		return state.Season, 0, false, nil
	}
}

func logCapture(logger log.Logger, res activities.ProjectionCaptureResult) {
	if res.Skipped {
		logger.Info("projection capture skipped", "season", res.Season, "week", res.Week, "trigger", res.Trigger, "reason", res.SkipReason)
		return
	}
	logger.Info("projection capture published",
		"season", res.Season, "week", res.Week, "trigger", res.Trigger,
		"capture_id", res.CaptureID, "idempotent", res.Idempotent,
		"phase", res.WeekPhase, "source_rows", res.SourceRows, "rows", res.Rows,
		"metadata_only_rows", res.MetadataOnlyRows, "status_observations", res.StatusObservations,
		"company_counts", res.CompanyCounts)
	if res.Status.MissingMetadata > 0 || res.Status.ConflictingDuplicates > 0 {
		logger.Warn("projection capture has player status gaps", "season", res.Season, "week", res.Week,
			"missing_metadata", res.Status.MissingMetadata, "missing_player_ids", res.Status.MissingMetadataPlayerIDs,
			"conflicting_duplicates", res.Status.ConflictingDuplicates)
	}
	if len(res.MissingCompanies) > 0 {
		logger.Warn("projection capture missing configured companies", "season", res.Season, "week", res.Week, "missing", res.MissingCompanies)
	}
	if res.ReplayEligible != nil && !*res.ReplayEligible {
		logger.Warn("projection capture not published for replay", "season", res.Season, "week", res.Week, "reason", res.ReplayNote)
	}
}
