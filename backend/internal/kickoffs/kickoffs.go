// Package kickoffs holds a week's NFL kickoffs and byes, which projection
// captures use to decide replay eligibility. The nflschedule package fills it.
package kickoffs

import (
	"fmt"

	"gorm.io/gorm"

	"backend/internal/models"
)

// Schedule holds kickoffs (one per team per game) and byes.
type Schedule struct {
	Kickoffs []models.NFLKickoff
	Byes     []models.NFLTeamBye
}

// Week identifies one week of a season.
type Week struct {
	Season string
	Week   int
}

// Unconfirmed returns, for each week in the schedule, the teams with neither
// a confirmed game nor a bye. A week with any cannot produce replay-eligible
// captures; a fully confirmed week maps to an empty list.
func (s Schedule) Unconfirmed() map[Week][]string {
	confirmed := map[Week]map[string]bool{}
	mark := func(w Week, team string, ok bool) {
		if confirmed[w] == nil {
			confirmed[w] = map[string]bool{}
		}
		confirmed[w][team] = ok
	}
	for _, k := range s.Kickoffs {
		mark(Week{k.Season, k.Week}, k.Team, k.Verified)
	}
	for _, b := range s.Byes {
		mark(Week{b.Season, b.Week}, b.Team, true)
	}
	out := make(map[Week][]string, len(confirmed))
	for w, teams := range confirmed {
		out[w] = []string{}
		for _, team := range models.NFLTeams {
			if !teams[team] {
				out[w] = append(out[w], team)
			}
		}
	}
	return out
}

// Replace swaps in the games and byes for every season/week s covers, in one
// transaction, so moved or cancelled games are replaced.
func Replace(db *gorm.DB, s Schedule) error {
	return db.Transaction(func(tx *gorm.DB) error {
		for w := range s.Unconfirmed() {
			for _, m := range []any{&models.NFLKickoff{}, &models.NFLTeamBye{}} {
				if err := tx.Where("season = ? AND week = ?", w.Season, w.Week).Delete(m).Error; err != nil {
					return fmt.Errorf("clear %s week %d: %w", w.Season, w.Week, err)
				}
			}
		}
		if len(s.Kickoffs) > 0 {
			if err := tx.CreateInBatches(s.Kickoffs, 200).Error; err != nil {
				return fmt.Errorf("insert kickoffs: %w", err)
			}
		}
		if len(s.Byes) > 0 {
			if err := tx.CreateInBatches(s.Byes, 200).Error; err != nil {
				return fmt.Errorf("insert byes: %w", err)
			}
		}
		return nil
	})
}
