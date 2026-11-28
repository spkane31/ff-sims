// Package kickoffs loads operator-supplied NFL kickoffs and byes, which
// projection captures use to decide replay eligibility.
package kickoffs

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"backend/internal/models"
)

// Header is the expected CSV header. kickoff is RFC 3339 with an offset
// (e.g. 2026-12-06T13:00:00-05:00); status is "confirmed" for times checked
// against the official NFL schedule or "provisional" otherwise. A team with
// no game gets its own line with status "bye", its code in away, and home and
// kickoff empty.
var Header = []string{"season", "week", "away", "home", "kickoff", "status"}

// Schedule holds parsed kickoffs (one per team per game) and byes.
type Schedule struct {
	Kickoffs []models.NFLKickoff
	Byes     []models.NFLTeamBye
}

// Week identifies one week of a season.
type Week struct {
	Season string
	Week   int
}

// ParseCSV reads one game or bye per line.
func ParseCSV(r io.Reader, source string) (Schedule, error) {
	var out Schedule
	cr := csv.NewReader(r)
	cr.TrimLeadingSpace = true
	header, err := cr.Read()
	if err != nil {
		return out, fmt.Errorf("read header: %w", err)
	}
	if !slices.Equal(header, Header) {
		return out, fmt.Errorf("header %q, want %q", strings.Join(header, ","), strings.Join(Header, ","))
	}
	seen := map[string]int{}
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return out, fmt.Errorf("line %d: %w", line, err)
		}
		season, away, home, status := rec[0], strings.ToUpper(rec[2]), strings.ToUpper(rec[3]), rec[5]
		week, err := strconv.Atoi(rec[1])
		if err != nil || week < 1 || week > 18 {
			return out, fmt.Errorf("line %d: week %q must be 1-18", line, rec[1])
		}
		if season == "" {
			return out, fmt.Errorf("line %d: season is required", line)
		}
		teams := []string{away, home}
		if status == "bye" {
			if home != "" || rec[4] != "" {
				return out, fmt.Errorf("line %d: a bye must leave home and kickoff empty", line)
			}
			teams = teams[:1]
		}
		for _, team := range teams {
			if !slices.Contains(models.NFLTeams, team) {
				return out, fmt.Errorf("line %d: unknown team %q (use Sleeper codes such as WAS, LAR, JAX)", line, team)
			}
			k := fmt.Sprintf("%s/%d/%s", season, week, team)
			if prev, ok := seen[k]; ok {
				return out, fmt.Errorf("line %d: %s already listed on line %d", line, k, prev)
			}
			seen[k] = line
		}
		if status == "bye" {
			out.Byes = append(out.Byes, models.NFLTeamBye{Season: season, Week: week, Team: away, Source: source})
			continue
		}
		if status != "confirmed" && status != "provisional" {
			return out, fmt.Errorf("line %d: status %q must be confirmed, provisional or bye", line, status)
		}
		kickoff, err := time.Parse(time.RFC3339, rec[4])
		if err != nil {
			return out, fmt.Errorf("line %d: kickoff %q: %w", line, rec[4], err)
		}
		for _, t := range [][2]string{{away, home}, {home, away}} {
			out.Kickoffs = append(out.Kickoffs, models.NFLKickoff{
				Season: season, Week: week, Team: t[0], Opponent: t[1],
				KickoffAt: kickoff.UTC(), Verified: status == "confirmed", Source: source,
			})
		}
	}
	if len(seen) == 0 {
		return out, errors.New("no games or byes in file")
	}
	return out, nil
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
// transaction, so a corrected file replaces moved or cancelled games.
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
