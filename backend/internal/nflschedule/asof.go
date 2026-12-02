package nflschedule

import (
	"fmt"
	"time"

	"gorm.io/gorm"

	"backend/internal/kickoffs"
	"backend/internal/models"
)

// AsOf returns a week's schedule as nfl_kickoffs / nfl_team_byes held it at
// the given time: each team's latest revision observed at or before it. A
// later flex or reschedule does not change the answer for an earlier time.
// Teams with no revision by then are absent, so Unconfirmed lists them.
func AsOf(db *gorm.DB, season string, week int, at time.Time) (kickoffs.Schedule, error) {
	var revs []models.NFLScheduleRevision
	err := db.Where("season = ? AND week = ? AND observed_at <= ?", season, week, at.UTC()).
		Order("observed_at, id").Find(&revs).Error
	if err != nil {
		return kickoffs.Schedule{}, fmt.Errorf("load revisions: %w", err)
	}
	latest := map[string]models.NFLScheduleRevision{}
	var order []string
	for _, r := range revs {
		if _, ok := latest[r.Team]; !ok {
			order = append(order, r.Team)
		}
		latest[r.Team] = r
	}
	var out kickoffs.Schedule
	for _, t := range order {
		r := latest[t]
		if r.IsBye {
			out.Byes = append(out.Byes, models.NFLTeamBye{Season: season, Week: week, Team: t, Source: r.Source, UpdatedAt: r.ObservedAt})
			continue
		}
		var k time.Time
		if r.KickoffAt != nil {
			k = r.KickoffAt.UTC()
		}
		out.Kickoffs = append(out.Kickoffs, models.NFLKickoff{Season: season, Week: week, Team: t, Opponent: r.Opponent,
			KickoffAt: k, Verified: r.Verified, Source: r.Source, UpdatedAt: r.ObservedAt})
	}
	return out, nil
}
