package nflschedule

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"backend/internal/models"
)

// Source is recorded on rows the refresh writes.
const Source = "espn+nflverse"

// Observation is what each feed said about one team's game when a week was
// worked out. It is kept on schedule revisions so disagreements stay visible.
type Observation struct {
	ESPNGameID, NFLverseGameID, SleeperGameID string
	ESPNKickoff                               time.Time
	ESPNTimeValid                             bool
	NFLverseKickoff                           *time.Time
}

// Week is one week worked out from the feeds: a row per team per game, the
// byes, and per-team feed observations.
type Week struct {
	Season       string
	Week         int
	Kickoffs     []models.NFLKickoff
	Byes         []models.NFLTeamBye
	Observations map[string]Observation
	// Postponed and Started hold, by team, ESPN's postponed and
	// in-progress-or-final flags for that team's game.
	Postponed map[string]bool
	Started   map[string]bool
	// FeedsReadAt is when the oldest of the feeds behind this week was read.
	// Apply uses it to reject results older than ones already applied.
	FeedsReadAt time.Time
	// Unconfirmed explains each game left unverified.
	Unconfirmed []string
	// Disagreements is the part of Unconfirmed that needs attention: feeds
	// disagreeing on a set time, or a postponed game. A time not yet set
	// (Week 18 before the NFL announces it) is not a disagreement.
	Disagreements []string
}

// Reconcile works out one week. It returns an error, and the week must be
// left as stored, when ESPN does not cover each of the 32 teams exactly once
// or the three feeds list different games. Otherwise every game is returned;
// one is verified only when ESPN marks its time valid, it is not postponed,
// and nflverse has the same matchup at the same kickoff.
func Reconcile(season string, week int, espn ESPNWeek, nflverse, sleeper []Game) (Week, error) {
	out := Week{Season: season, Week: week, Observations: map[string]Observation{},
		Postponed: map[string]bool{}, Started: map[string]bool{}}

	seen := map[string]string{}
	claim := func(team, what string) error {
		if prev, ok := seen[team]; ok {
			return fmt.Errorf("week %d: %s appears twice in espn (%s and %s)", week, team, prev, what)
		}
		seen[team] = what
		return nil
	}
	for _, g := range espn.Games {
		if err := claim(g.Away, g.pair()); err != nil {
			return out, err
		}
		if err := claim(g.Home, g.pair()); err != nil {
			return out, err
		}
	}
	for _, t := range espn.Byes {
		if err := claim(t, "bye"); err != nil {
			return out, err
		}
	}
	var missing []string
	for _, t := range models.NFLTeams {
		if _, ok := seen[t]; !ok {
			missing = append(missing, t)
		}
	}
	if len(missing) > 0 {
		return out, fmt.Errorf("week %d: espn has no game or bye for %s", week, strings.Join(missing, ","))
	}

	espnPairs := pairSet(espn.Games)
	if diff := comparePairs(espnPairs, pairSet(nflverse)); diff != "" {
		return out, fmt.Errorf("week %d: espn and nflverse list different games: %s", week, diff)
	}
	if diff := comparePairs(espnPairs, pairSet(sleeper)); diff != "" {
		return out, fmt.Errorf("week %d: espn and sleeper list different games: %s", week, diff)
	}

	nflverseByPair := map[string]Game{}
	for _, g := range nflverse {
		nflverseByPair[g.pair()] = g
	}
	sleeperByPair := map[string]Game{}
	for _, g := range sleeper {
		sleeperByPair[g.pair()] = g
	}
	for _, g := range espn.Games {
		nv := nflverseByPair[g.pair()]
		nvKickoff := nv.Kickoff
		kickoff := g.Kickoff
		verified := false
		switch {
		case g.Postponed:
			msg := fmt.Sprintf("%s at %s: postponed or canceled on espn", g.Away, g.Home)
			out.Unconfirmed = append(out.Unconfirmed, msg)
			out.Disagreements = append(out.Disagreements, msg)
		case !g.TimeValid:
			// ESPN's placeholder time is meaningless; keep nflverse's as the candidate.
			kickoff = nvKickoff
			out.Unconfirmed = append(out.Unconfirmed, fmt.Sprintf("%s at %s: time not set on espn", g.Away, g.Home))
		case !nvKickoff.Equal(g.Kickoff):
			msg := fmt.Sprintf("%s at %s: espn %s, nflverse %s",
				g.Away, g.Home, g.Kickoff.Format(time.RFC3339), nvKickoff.Format(time.RFC3339))
			out.Unconfirmed = append(out.Unconfirmed, msg)
			out.Disagreements = append(out.Disagreements, msg)
		default:
			verified = true
		}
		obs := Observation{ESPNGameID: g.ID, NFLverseGameID: nv.ID, SleeperGameID: sleeperByPair[g.pair()].ID,
			ESPNKickoff: g.Kickoff, ESPNTimeValid: g.TimeValid, NFLverseKickoff: &nvKickoff}
		for _, side := range [][2]string{{g.Away, g.Home}, {g.Home, g.Away}} {
			out.Kickoffs = append(out.Kickoffs, models.NFLKickoff{
				Season: season, Week: week, Team: side[0], Opponent: side[1],
				KickoffAt: kickoff, Verified: verified, Source: Source,
			})
			out.Observations[side[0]] = obs
			out.Postponed[side[0]] = g.Postponed
			out.Started[side[0]] = g.Started
		}
	}
	for _, t := range espn.Byes {
		out.Byes = append(out.Byes, models.NFLTeamBye{Season: season, Week: week, Team: t, Source: Source})
	}
	sort.Slice(out.Kickoffs, func(i, j int) bool { return out.Kickoffs[i].Team < out.Kickoffs[j].Team })
	sort.Slice(out.Byes, func(i, j int) bool { return out.Byes[i].Team < out.Byes[j].Team })
	return out, nil
}

func pairSet(games []Game) map[string]int {
	m := map[string]int{}
	for _, g := range games {
		m[g.pair()]++
	}
	return m
}

// comparePairs describes how two feeds' matchups differ, or returns "".
func comparePairs(a, b map[string]int) string {
	var diffs []string
	for p, n := range a {
		if b[p] != n {
			diffs = append(diffs, fmt.Sprintf("%s (%d vs %d)", p, n, b[p]))
		}
	}
	for p, n := range b {
		if _, ok := a[p]; !ok {
			diffs = append(diffs, fmt.Sprintf("%s (0 vs %d)", p, n))
		}
	}
	sort.Strings(diffs)
	return strings.Join(diffs, ", ")
}
