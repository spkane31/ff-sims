package workflows_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"backend/internal/activities"
	"backend/internal/models"
	"backend/internal/sleeper"
	"backend/internal/workflows"
)

func TestProjectionDailySweep_CapturesRemainingWeeksAndReportsFailures(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	pa := &activities.ProjectionActivities{}

	env.OnActivity(pa.GetProjectionNFLState, mock.Anything).
		Return(sleeper.NFLState{Season: "2026", SeasonType: "regular", Week: 17}, nil)
	env.OnActivity(pa.CaptureProjections, mock.Anything, mock.MatchedBy(func(p activities.CaptureProjectionsParams) bool {
		return p.Week == 17 && p.CurrentWeek == 17 && p.Trigger == models.ProjectionTriggerDailySweep && p.CaptureKey != ""
	})).Return(activities.ProjectionCaptureResult{Season: "2026", Week: 17, CaptureID: 1, Rows: 300}, nil).Once()
	env.OnActivity(pa.CaptureProjections, mock.Anything, mock.MatchedBy(func(p activities.CaptureProjectionsParams) bool {
		return p.Week == 18
	})).Return(activities.ProjectionCaptureResult{}, temporal.NewNonRetryableApplicationError("empty projection response", "x", nil)).Once()
	missed := activities.MissedWindow{
		KickoffWindow: activities.KickoffWindow{Season: "2026", Week: 17, KickoffAt: time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC)},
		Games:         []string{"DAL-SEA rotowire"},
	}
	env.OnActivity(pa.ReportProjectionHealth, mock.Anything, activities.ProjectionHealthParams{Season: "2026", Weeks: []int{17, 16}}).
		Return(activities.ProjectionHealth{MissedWindows: []activities.MissedWindow{missed}, LastCaptureAge: time.Minute}, nil).Once()
	env.OnActivity(pa.PruneProjectionCaptures, mock.Anything).Return(int64(3), nil).Once()

	env.ExecuteWorkflow(workflows.ProjectionDailySweep)

	require.True(t, env.IsWorkflowCompleted())
	err := env.GetWorkflowError()
	require.Error(t, err)
	require.Contains(t, err.Error(), "18: ")
	var appErr *temporal.ApplicationError
	require.True(t, errors.As(err, &appErr))
	var report workflows.ProjectionSweepReport
	require.NoError(t, appErr.Details(&report))
	require.Len(t, report.Captures, 1)
	require.Len(t, report.FailedWeeks, 1)
	require.Equal(t, []activities.MissedWindow{missed}, report.MissedWindows)
	require.Equal(t, int64(3), report.Pruned)
	env.AssertExpectations(t)
}

func TestProjectionDailySweep_SkipsOutsideSeason(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	pa := &activities.ProjectionActivities{}
	env.OnActivity(pa.GetProjectionNFLState, mock.Anything).
		Return(sleeper.NFLState{Season: "2026", SeasonType: "post", Week: 1}, nil)

	env.ExecuteWorkflow(workflows.ProjectionDailySweep)

	require.NoError(t, env.GetWorkflowError())
	env.AssertNotCalled(t, "CaptureProjections", mock.Anything, mock.Anything)
}

func TestProjectionPregameCapture_CapturesEveryDueWindowWithoutWaiting(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	pa := &activities.ProjectionActivities{}
	first := time.Date(2026, 12, 6, 21, 5, 0, 0, time.UTC)
	second := first.Add(20 * time.Minute)
	env.SetStartTime(second.Add(-time.Hour))
	env.SetOnTimerScheduledListener(func(string, time.Duration) {
		t.Error("pregame capture must not hold a timer: a deploy would strand it")
	})
	env.OnActivity(pa.ListDueKickoffWindows, mock.Anything).Return([]activities.KickoffWindow{
		{Season: "2026", Week: 13, KickoffAt: first},
		{Season: "2026", Week: 13, KickoffAt: second},
	}, nil).Once()
	forWindow := func(at time.Time) any {
		return mock.MatchedBy(func(p activities.CaptureProjectionsParams) bool {
			return p.Week == 13 && p.CurrentWeek == 13 && p.Trigger == models.ProjectionTriggerPregame &&
				p.CaptureKey != "" && p.WindowKickoff != nil && p.WindowKickoff.Equal(at)
		})
	}
	// The first window failing must not cost the second its capture.
	env.OnActivity(pa.CaptureProjections, mock.Anything, forWindow(first)).
		Return(activities.ProjectionCaptureResult{}, temporal.NewNonRetryableApplicationError("empty projection response", "x", nil)).Once()
	env.OnActivity(pa.CaptureProjections, mock.Anything, forWindow(second)).
		Return(activities.ProjectionCaptureResult{CaptureID: 7}, nil).Once()

	env.ExecuteWorkflow(workflows.ProjectionPregameCapture)

	var appErr *temporal.ApplicationError
	require.True(t, errors.As(env.GetWorkflowError(), &appErr))
	var report workflows.PregameCaptureReport
	require.NoError(t, appErr.Details(&report))
	require.Len(t, report.Captures, 1)
	require.Len(t, report.FailedWindows, 1)
	env.AssertExpectations(t)
}

func TestProjectionManualCapture_DefaultsToCurrentWeek(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	pa := &activities.ProjectionActivities{}
	env.OnActivity(pa.GetProjectionNFLState, mock.Anything).
		Return(sleeper.NFLState{Season: "2026", SeasonType: "regular", Week: 13}, nil)
	env.OnActivity(pa.CaptureProjections, mock.Anything, mock.MatchedBy(func(p activities.CaptureProjectionsParams) bool {
		return p.Season == "2026" && p.Week == 13 && p.CurrentWeek == 13 && p.Trigger == models.ProjectionTriggerManual
	})).Return(activities.ProjectionCaptureResult{CaptureID: 9}, nil).Once()

	env.ExecuteWorkflow(workflows.ProjectionManualCapture, workflows.ManualCaptureParams{})

	require.NoError(t, env.GetWorkflowError())
	env.AssertExpectations(t)
}
