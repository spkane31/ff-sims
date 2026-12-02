package workflows

import (
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"backend/internal/activities"
	"backend/internal/nflschedule"
)

// NFLScheduleRefresh loads the NFL schedule from the current week through
// Week 18 into nfl_kickoffs and nfl_team_byes, which drive pregame projection
// captures. It runs on a Temporal schedule; start it by hand with
// `temporal workflow start --task-queue sleeper-projections --type NFLScheduleRefresh`.
// It fails after applying every week if any week failed its checks or the
// feeds disagree on a set kickoff, so problems show in Temporal; games
// without a set time (Week 18 until announced) are not failures.
func NFLScheduleRefresh(ctx workflow.Context) (nflschedule.Report, error) {
	sa := &activities.ScheduleActivities{}
	actCtx := workflow.WithActivityOptions(ctx, defaultActivityOptions)
	logger := workflow.GetLogger(ctx)

	var report nflschedule.Report
	season, current, ok, err := resolveProjectionWeek(ctx, actCtx)
	if err != nil {
		return report, err
	}
	if !ok {
		logger.Info("nfl schedule refresh skipped outside regular season", "season", season)
		return report, nil
	}

	refreshCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 10 * time.Minute,
		RetryPolicy:         defaultActivityOptions.RetryPolicy,
	})
	if err := workflow.ExecuteActivity(refreshCtx, sa.RefreshNFLSchedule,
		activities.RefreshNFLScheduleParams{Season: season, FromWeek: current}).Get(ctx, &report); err != nil {
		return report, err
	}
	for _, w := range report.Weeks {
		if w.NoHistory {
			logger.Warn("nfl_schedule_revisions missing; apply migration 037 to keep schedule history", "week", w.Week)
		}
		logger.Info("nfl schedule week", "season", w.Season, "week", w.Week, "changed", w.Changed,
			"revisions", w.Revisions, "unconfirmed", len(w.Unconfirmed), "kept", w.Kept, "skipped", w.Skipped)
	}

	problems := append([]string{}, report.FailedWeeks...)
	problems = append(problems, report.Disagreements()...)
	if len(problems) > 0 {
		return report, temporal.NewApplicationError(
			"nfl schedule refresh needs attention: "+strings.Join(problems, "; "),
			"NFLScheduleProblems", report)
	}
	return report, nil
}
