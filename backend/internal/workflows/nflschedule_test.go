package workflows_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"backend/internal/activities"
	"backend/internal/nflschedule"
	"backend/internal/sleeper"
	"backend/internal/workflows"
)

func TestNFLScheduleRefresh_RefreshesFromCurrentWeek(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	pa := &activities.ProjectionActivities{}
	sa := &activities.ScheduleActivities{}

	env.OnActivity(pa.GetProjectionNFLState, mock.Anything).
		Return(sleeper.NFLState{Season: "2026", SeasonType: "regular", Week: 14}, nil)
	// Week 18 without set times is reported as unconfirmed, not a problem.
	env.OnActivity(sa.RefreshNFLSchedule, mock.Anything, activities.RefreshNFLScheduleParams{Season: "2026", FromWeek: 14}).
		Return(nflschedule.Report{Season: "2026", FromWeek: 14, Weeks: []nflschedule.ApplyResult{
			{Season: "2026", Week: 14, Changed: true},
			{Season: "2026", Week: 18, Unconfirmed: []string{"NYJ at BUF: time not set on espn"}},
		}}, nil).Once()

	env.ExecuteWorkflow(workflows.NFLScheduleRefresh)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var report nflschedule.Report
	require.NoError(t, env.GetWorkflowResult(&report))
	require.Len(t, report.Weeks, 2)
}

func TestNFLScheduleRefresh_FailsOnDisagreementsAndFailedWeeks(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	pa := &activities.ProjectionActivities{}
	sa := &activities.ScheduleActivities{}

	env.OnActivity(pa.GetProjectionNFLState, mock.Anything).
		Return(sleeper.NFLState{Season: "2026", SeasonType: "regular", Week: 14}, nil)
	env.OnActivity(sa.RefreshNFLSchedule, mock.Anything, mock.Anything).
		Return(nflschedule.Report{Season: "2026", FromWeek: 14,
			Weeks:       []nflschedule.ApplyResult{{Season: "2026", Week: 14, Disagreements: []string{"NYG at SEA: espn x, nflverse y"}}},
			FailedWeeks: []string{"15: espn and sleeper list different games"},
		}, nil).Once()

	env.ExecuteWorkflow(workflows.NFLScheduleRefresh)

	require.True(t, env.IsWorkflowCompleted())
	err := env.GetWorkflowError()
	require.Error(t, err)
	require.Contains(t, err.Error(), "week 14: NYG at SEA")
	require.Contains(t, err.Error(), "15: espn and sleeper")
	var appErr *temporal.ApplicationError
	require.True(t, errors.As(err, &appErr))
	var report nflschedule.Report
	require.NoError(t, appErr.Details(&report))
	require.Len(t, report.Weeks, 1)
}

func TestNFLScheduleRefresh_SkipsOutsideSeason(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	pa := &activities.ProjectionActivities{}

	env.OnActivity(pa.GetProjectionNFLState, mock.Anything).
		Return(sleeper.NFLState{Season: "2026", SeasonType: "post", Week: 1}, nil)

	env.ExecuteWorkflow(workflows.NFLScheduleRefresh)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
}
