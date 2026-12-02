package nflschedule

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// LastRegularSeasonWeek is the final week the refresh covers.
const LastRegularSeasonWeek = 18

// Report is the result of one refresh.
type Report struct {
	Season      string
	FromWeek    int
	NFLverseSHA string
	Weeks       []ApplyResult
	// FailedWeeks are weeks left as stored because the feeds failed checks.
	FailedWeeks []string
}

// Disagreements returns every week's feed disagreements, prefixed by week.
func (r Report) Disagreements() []string {
	var out []string
	for _, w := range r.Weeks {
		for _, d := range w.Disagreements {
			out = append(out, fmt.Sprintf("week %d: %s", w.Week, d))
		}
	}
	return out
}

// Refresh reads the feeds and applies every week from fromWeek through
// Week 18. A feed that cannot be read at all fails the refresh; a week that
// fails its checks is reported and the others still load.
func Refresh(ctx context.Context, db *gorm.DB, f *Fetcher, season string, fromWeek int, now time.Time) (Report, error) {
	rep := Report{Season: season, FromWeek: fromWeek}
	sleeperWeeks, err := f.SleeperWeeks(ctx, season)
	if err != nil {
		return rep, fmt.Errorf("sleeper schedule: %w", err)
	}
	nflverseWeeks, sha, err := f.NFLverseWeeks(ctx, season)
	if err != nil {
		return rep, fmt.Errorf("nflverse schedule: %w", err)
	}
	rep.NFLverseSHA = sha
	for week := max(fromWeek, 1); week <= LastRegularSeasonWeek; week++ {
		espn, err := f.ESPNWeek(ctx, season, week)
		if err != nil {
			rep.FailedWeeks = append(rep.FailedWeeks, fmt.Sprintf("%d: espn: %v", week, err))
			continue
		}
		w, err := Reconcile(season, week, espn, nflverseWeeks[week], sleeperWeeks[week])
		if err != nil {
			rep.FailedWeeks = append(rep.FailedWeeks, fmt.Sprintf("%d: %v", week, err))
			continue
		}
		res, err := Apply(db, w, sha, now)
		if err != nil {
			return rep, fmt.Errorf("apply week %d: %w", week, err)
		}
		rep.Weeks = append(rep.Weeks, res)
	}
	return rep, nil
}
