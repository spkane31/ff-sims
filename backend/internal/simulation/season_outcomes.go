package simulation

import (
	"backend/internal/models"
	"math/rand"
	"sort"
)

// SeasonOutcome holds one team's simulated results over the season so far.
// WinDistribution[w] is the probability of w wins and PlaceDistribution[p] the
// probability of finishing in place p+1.
type SeasonOutcome struct {
	WinDistribution   []float64
	PlaceDistribution []float64
}

// SimulateSeasonOutcomes replays the completed regular-season weeks through
// throughWeek against numSims random schedules drawn from the league's
// schedule model (ScheduleGenerator: at most two games per pair and no
// back-to-back rematches), keeping every team's real weekly scores. Each
// simulated season ranks teams by wins, then by points scored, which does not
// depend on the schedule. It returns nil when there is nothing to simulate or
// the league has an odd number of teams.
func SimulateSeasonOutcomes(schedule []*models.Matchup, throughWeek uint, numSims int, rng *rand.Rand) (map[uint]SeasonOutcome, error) {
	var played []*models.Matchup
	for _, m := range schedule {
		if m.Week <= throughWeek {
			played = append(played, m)
		}
	}

	teamWeeklyScores, weeks := extractTeamWeeklyScores(played)
	if len(weeks) == 0 || numSims <= 0 || len(teamWeeklyScores)%2 != 0 {
		return nil, nil
	}

	teamIDs := make([]uint, 0, len(teamWeeklyScores))
	pointsFor := make(map[uint]float64, len(teamWeeklyScores))
	for teamID, scores := range teamWeeklyScores {
		teamIDs = append(teamIDs, teamID)
		for _, score := range scores {
			pointsFor[teamID] += score
		}
	}
	// Sort so a seeded rng gives the same result run to run, and so the rare
	// tie on both wins and points always breaks the same way.
	sort.Slice(teamIDs, func(i, j int) bool { return teamIDs[i] < teamIDs[j] })

	generator := &ScheduleGenerator{
		config: ScheduleConfig{NumTeams: len(teamIDs), RegularWeeks: len(weeks), MaxGamesVsTeam: 2},
		rand:   rng,
	}

	winCounts := make(map[uint][]int, len(teamIDs))
	placeCounts := make(map[uint][]int, len(teamIDs))
	for _, teamID := range teamIDs {
		winCounts[teamID] = make([]int, len(weeks)+1)
		placeCounts[teamID] = make([]int, len(teamIDs))
	}

	order := make([]uint, len(teamIDs))
	wins := make(map[uint]int, len(teamIDs))
	for sim := 0; sim < numSims; sim++ {
		pairings, err := generator.generatePairings(teamIDs, len(weeks))
		if err != nil {
			return nil, err
		}

		clear(wins)
		for i, pairs := range pairings {
			week := weeks[i]
			for _, pair := range pairs {
				score1, ok1 := teamWeeklyScores[pair[0]][week]
				score2, ok2 := teamWeeklyScores[pair[1]][week]
				if !ok1 || !ok2 {
					continue
				}
				if score1 > score2 {
					wins[pair[0]]++
				} else if score2 > score1 {
					wins[pair[1]]++
				}
			}
		}

		copy(order, teamIDs)
		sort.SliceStable(order, func(i, j int) bool {
			a, b := order[i], order[j]
			if wins[a] != wins[b] {
				return wins[a] > wins[b]
			}
			return pointsFor[a] > pointsFor[b]
		})
		for place, teamID := range order {
			winCounts[teamID][wins[teamID]]++
			placeCounts[teamID][place]++
		}
	}

	outcomes := make(map[uint]SeasonOutcome, len(teamIDs))
	for _, teamID := range teamIDs {
		outcomes[teamID] = SeasonOutcome{
			WinDistribution:   toProbabilities(winCounts[teamID], numSims),
			PlaceDistribution: toProbabilities(placeCounts[teamID], numSims),
		}
	}
	return outcomes, nil
}

func toProbabilities(counts []int, total int) []float64 {
	probabilities := make([]float64, len(counts))
	for i, count := range counts {
		probabilities[i] = float64(count) / float64(total)
	}
	return probabilities
}
