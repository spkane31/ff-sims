package activities

import (
	"context"
	"time"

	"gorm.io/gorm"

	"backend/internal/nflschedule"
)

// ScheduleActivities refreshes the NFL schedule that pregame captures and
// replay read.
type ScheduleActivities struct {
	DB      *gorm.DB
	Fetcher *nflschedule.Fetcher
	// Now overrides the clock in tests.
	Now func() time.Time
}

// RefreshNFLScheduleParams selects the season and first week to refresh.
type RefreshNFLScheduleParams struct {
	Season   string
	FromWeek int
}

// RefreshNFLSchedule reads ESPN, nflverse and Sleeper and applies every week
// from FromWeek through Week 18.
func (a *ScheduleActivities) RefreshNFLSchedule(ctx context.Context, p RefreshNFLScheduleParams) (nflschedule.Report, error) {
	clock := time.Now
	if a.Now != nil {
		clock = a.Now
	}
	return nflschedule.Refresh(ctx, a.DB, a.Fetcher, p.Season, p.FromWeek, clock)
}
