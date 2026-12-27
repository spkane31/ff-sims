package tradeeval

import (
	"fmt"
	"time"
)

// TeamProjection is one team's best-lineup total for a week. Points is nil
// when the week has no projection capture.
type TeamProjection struct {
	TeamID uint     `json:"teamId"`
	Points *float64 `json:"points"`
}

// ProjectedWeek is every team's projection for one week.
type ProjectedWeek struct {
	Week                  int              `json:"week"`
	Projections           string           `json:"projections"` // "available" or "unavailable"
	ProjectionsCapturedAt *time.Time       `json:"projectionsCapturedAt"`
	Teams                 []TeamProjection `json:"teams"`
}

// Project returns each team's best weekly lineup total with no trade, using
// the same lineup rules as Evaluate: IR players never start and a player
// without a projection counts as 0.
func Project(slotCounts map[int]int, teams []Team, weeks []Week, scoring Scoring) ([]ProjectedWeek, error) {
	if !scoring.Valid() {
		return nil, &RequestError{Msg: fmt.Sprintf("unknown scoring %q", scoring)}
	}
	slots := startingSlots(slotCounts)
	out := make([]ProjectedWeek, 0, len(weeks))
	for _, wk := range weeks {
		pw := ProjectedWeek{Week: wk.Week, Projections: "unavailable", Teams: make([]TeamProjection, len(teams))}
		for i, t := range teams {
			pw.Teams[i].TeamID = t.ID
		}
		if wk.CapturedAt != nil {
			captured := *wk.CapturedAt
			pw.Projections, pw.ProjectionsCapturedAt = "available", &captured
			for i, t := range teams {
				l, _, err := best(slots, t, wk.Points, scoring, nil)
				if err != nil {
					return nil, err
				}
				points := l.Points
				pw.Teams[i].Points = &points
			}
		}
		out = append(out, pw)
	}
	return out, nil
}
