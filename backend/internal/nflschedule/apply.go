package nflschedule

import (
	"fmt"
	"sort"
	"time"

	"gorm.io/gorm"

	"backend/internal/models"
)

// ApplyResult reports what Apply did to one week.
type ApplyResult struct {
	Season string
	Week   int
	// Changed is true when nfl_kickoffs / nfl_team_byes were rewritten.
	Changed   bool
	Revisions int
	// Kept lists games left as stored and why.
	Kept []string
	// Skipped is set when the week was left untouched as a whole.
	Skipped       string
	Unconfirmed   []string
	Disagreements []string
	// NoHistory is set when nfl_schedule_revisions does not exist yet
	// (migration 037 not applied): the week still loads, unrecorded.
	NoHistory bool
}

// entry is one team's stored state for a week: a game or a bye.
type entry struct {
	bye      bool
	opponent string
	kickoff  time.Time
	verified bool
	source   string
}

func (e entry) settled() bool { return e.bye || e.verified }

func (e entry) same(o entry) bool {
	return e.bye == o.bye && e.opponent == o.opponent && e.kickoff.Equal(o.kickoff) && e.verified == o.verified
}

// Apply merges a worked-out week into nfl_kickoffs and nfl_team_byes and
// records a revision for every team whose stored row or feed observation
// changed. Guard rails:
//   - a team whose stored confirmed game has kicked off keeps its row, and so
//     does any team the new data would pair with it;
//   - an unconfirmed game never replaces a confirmed one for the same matchup;
//   - a complete week (every team confirmed or on bye) is never replaced by
//     an incomplete one.
func Apply(db *gorm.DB, w Week, sha string, now time.Time) (ApplyResult, error) {
	res := ApplyResult{Season: w.Season, Week: w.Week, Unconfirmed: w.Unconfirmed, Disagreements: w.Disagreements}
	now = now.UTC()

	var storedKickoffs []models.NFLKickoff
	var storedByes []models.NFLTeamBye
	if err := db.Where("season = ? AND week = ?", w.Season, w.Week).Find(&storedKickoffs).Error; err != nil {
		return res, fmt.Errorf("load kickoffs: %w", err)
	}
	if err := db.Where("season = ? AND week = ?", w.Season, w.Week).Find(&storedByes).Error; err != nil {
		return res, fmt.Errorf("load byes: %w", err)
	}
	stored := map[string]entry{}
	for _, k := range storedKickoffs {
		stored[k.Team] = entry{opponent: k.Opponent, kickoff: k.KickoffAt.UTC(), verified: k.Verified, source: k.Source}
	}
	for _, b := range storedByes {
		stored[b.Team] = entry{bye: true, source: b.Source}
	}
	locked := func(team string) bool {
		e, ok := stored[team]
		return ok && !e.bye && e.verified && !e.kickoff.After(now)
	}

	merged := map[string]entry{}
	keep := func(team string) {
		if e, ok := stored[team]; ok {
			merged[team] = e
		}
	}
	seen := map[string]bool{}
	for _, k := range w.Kickoffs {
		if seen[k.Team] {
			continue
		}
		seen[k.Team], seen[k.Opponent] = true, true
		a, b := k.Team, k.Opponent
		sa, okA := stored[a]
		sb, okB := stored[b]
		switch {
		case locked(a) || locked(b):
			keep(a)
			keep(b)
			res.Kept = append(res.Kept, fmt.Sprintf("%s-%s: stored game has kicked off", a, b))
		case !k.Verified && okA && okB && sa.verified && sb.verified && !sa.bye && sa.opponent == b && sb.opponent == a:
			keep(a)
			keep(b)
			res.Kept = append(res.Kept, fmt.Sprintf("%s-%s: keeping confirmed kickoff while feeds are unconfirmed", a, b))
		default:
			e := entry{kickoff: k.KickoffAt.UTC(), verified: k.Verified, source: Source}
			ea, eb := e, e
			ea.opponent, eb.opponent = b, a
			merged[a], merged[b] = ea, eb
		}
	}
	for _, by := range w.Byes {
		if locked(by.Team) {
			keep(by.Team)
			continue
		}
		merged[by.Team] = entry{bye: true, source: Source}
	}

	if complete(stored) && !complete(merged) {
		res.Skipped = "stored week is complete and the new result is not"
		return res, nil
	}

	changed := len(merged) != len(stored)
	for t, e := range merged {
		if s, ok := stored[t]; !ok || !s.same(e) {
			changed = true
		}
	}

	teams := make([]string, 0, len(merged))
	for t := range merged {
		teams = append(teams, t)
	}
	sort.Strings(teams)
	var newRevs []models.NFLScheduleRevision
	res.NoHistory = !db.Migrator().HasTable(&models.NFLScheduleRevision{})
	if !res.NoHistory {
		var revs []models.NFLScheduleRevision
		if err := db.Where("season = ? AND week = ?", w.Season, w.Week).Order("observed_at, id").Find(&revs).Error; err != nil {
			return res, fmt.Errorf("load revisions: %w", err)
		}
		latest := map[string]models.NFLScheduleRevision{}
		for _, r := range revs {
			latest[r.Team] = r
		}
		for _, t := range teams {
			r := revision(w, t, merged[t], sha, now)
			if prev, ok := latest[t]; ok && sameRevision(prev, r) {
				continue
			}
			newRevs = append(newRevs, r)
		}
	}

	if !changed && len(newRevs) == 0 {
		return res, nil
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if changed {
			for _, m := range []any{&models.NFLKickoff{}, &models.NFLTeamBye{}} {
				if err := tx.Where("season = ? AND week = ?", w.Season, w.Week).Delete(m).Error; err != nil {
					return fmt.Errorf("clear week: %w", err)
				}
			}
			var ks []models.NFLKickoff
			var bs []models.NFLTeamBye
			for _, t := range teams {
				e := merged[t]
				if e.bye {
					bs = append(bs, models.NFLTeamBye{Season: w.Season, Week: w.Week, Team: t, Source: e.source})
					continue
				}
				ks = append(ks, models.NFLKickoff{Season: w.Season, Week: w.Week, Team: t, Opponent: e.opponent,
					KickoffAt: e.kickoff, Verified: e.verified, Source: e.source})
			}
			if len(ks) > 0 {
				if err := tx.Create(&ks).Error; err != nil {
					return fmt.Errorf("insert kickoffs: %w", err)
				}
			}
			if len(bs) > 0 {
				if err := tx.Create(&bs).Error; err != nil {
					return fmt.Errorf("insert byes: %w", err)
				}
			}
		}
		if len(newRevs) > 0 {
			if err := tx.Create(&newRevs).Error; err != nil {
				return fmt.Errorf("insert revisions: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	res.Changed = changed
	res.Revisions = len(newRevs)
	return res, nil
}

func complete(m map[string]entry) bool {
	for _, t := range models.NFLTeams {
		if e, ok := m[t]; !ok || !e.settled() {
			return false
		}
	}
	return true
}

func revision(w Week, team string, e entry, sha string, now time.Time) models.NFLScheduleRevision {
	r := models.NFLScheduleRevision{
		Season: w.Season, Week: w.Week, Team: team, IsBye: e.bye, Opponent: e.opponent,
		Verified: e.bye || e.verified, Source: e.source, NFLverseSHA: sha, ObservedAt: now,
	}
	if !e.bye {
		k := e.kickoff
		r.KickoffAt = &k
	}
	if o, ok := w.Observations[team]; ok {
		ek, valid := o.ESPNKickoff, o.ESPNTimeValid
		r.ESPNKickoffAt, r.ESPNTimeValid = &ek, &valid
		r.NFLverseKickoffAt = o.NFLverseKickoff
		r.ESPNGameID, r.NFLverseGameID, r.SleeperGameID = o.ESPNGameID, o.NFLverseGameID, o.SleeperGameID
	}
	return r
}

// sameRevision ignores SHA and observation time, so an unchanged schedule in
// a new nflverse commit adds no row.
func sameRevision(a, b models.NFLScheduleRevision) bool {
	return a.IsBye == b.IsBye && a.Opponent == b.Opponent &&
		a.ESPNGameID == b.ESPNGameID && a.NFLverseGameID == b.NFLverseGameID && a.SleeperGameID == b.SleeperGameID && a.Verified == b.Verified && a.Source == b.Source &&
		timeEq(a.KickoffAt, b.KickoffAt) && timeEq(a.ESPNKickoffAt, b.ESPNKickoffAt) &&
		boolEq(a.ESPNTimeValid, b.ESPNTimeValid) && timeEq(a.NFLverseKickoffAt, b.NFLverseKickoffAt)
}

func timeEq(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func boolEq(a, b *bool) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
