package simulation

import (
	"backend/internal/models"
	"math"
	"math/rand"
	"testing"
)

// seasonMatchups builds one completed regular-season week per row of scores,
// where scores[w][i] is team i+1's score in week w+1. The real pairings do not
// matter to the simulation, so teams are paired in ID order.
func seasonMatchups(scores [][]float64) []*models.Matchup {
	var matchups []*models.Matchup
	for w, week := range scores {
		for i := 0; i+1 < len(week); i += 2 {
			m := createTestMatchup(uint(i+1), uint(i+2), week[i], week[i+1], true)
			m.Week = uint(w + 1)
			matchups = append(matchups, m)
		}
	}
	return matchups
}

func assertDistribution(t *testing.T, name string, got []float64, wantLen int) {
	t.Helper()
	if len(got) != wantLen {
		t.Fatalf("%s has %d entries, want %d", name, len(got), wantLen)
	}
	var total float64
	for _, p := range got {
		total += p
	}
	if math.Abs(total-1) > 1e-9 {
		t.Errorf("%s sums to %f, want 1", name, total)
	}
}

func TestSimulateSeasonOutcomes_DominantTeamFinishesFirst(t *testing.T) {
	// Team 1 has the top score every week and team 4 the bottom score.
	scores := [][]float64{
		{150, 100, 90, 50},
		{140, 110, 95, 60},
		{145, 90, 100, 55},
	}
	outcomes, err := SimulateSeasonOutcomes(seasonMatchups(scores), 3, 2000, rand.New(rand.NewSource(1)))
	if err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 4 {
		t.Fatalf("got outcomes for %d teams, want 4", len(outcomes))
	}
	for _, outcome := range outcomes {
		assertDistribution(t, "win distribution", outcome.WinDistribution, 4)
		assertDistribution(t, "place distribution", outcome.PlaceDistribution, 4)
	}
	if p := outcomes[1].PlaceDistribution[0]; p != 1 {
		t.Errorf("team 1 P(1st) = %f, want 1", p)
	}
	if p := outcomes[1].WinDistribution[3]; p != 1 {
		t.Errorf("team 1 P(3 wins) = %f, want 1", p)
	}
	if p := outcomes[4].PlaceDistribution[3]; p != 1 {
		t.Errorf("team 4 P(4th) = %f, want 1", p)
	}
}

func TestSimulateSeasonOutcomes_NoBackToBackRematches(t *testing.T) {
	// Team 1 has the top score both weeks and team 2 the second. Team 2 loses
	// only to team 1, and the league never schedules the same opponent in
	// consecutive weeks, so team 2 cannot go 0-2. Pairing each week
	// independently would give team 2 a 1/9 chance of 0 wins.
	scores := [][]float64{
		{150, 120, 90, 80},
		{150, 120, 90, 80},
	}
	outcomes, err := SimulateSeasonOutcomes(seasonMatchups(scores), 2, 5000, rand.New(rand.NewSource(1)))
	if err != nil {
		t.Fatal(err)
	}
	if p := outcomes[2].WinDistribution[0]; p != 0 {
		t.Errorf("team 2 P(0 wins) = %f, want 0", p)
	}
	if p := outcomes[2].WinDistribution[1]; math.Abs(p-2.0/3.0) > 0.03 {
		t.Errorf("team 2 P(1 win) = %f, want about 2/3", p)
	}
}

func TestSimulateSeasonOutcomes_PointsBreakWinTies(t *testing.T) {
	// Team 4 wins at most one game (it only beats team 1 in week 2) and team 3
	// always wins at least one, so team 4 can finish first only by winning a
	// 1-1 tie against team 3. Team 3 scored more points (197 to 194), so it
	// must take every such tie.
	scores := [][]float64{
		{100, 99, 98, 97},
		{1, 99, 98, 97},
	}
	outcomes, err := SimulateSeasonOutcomes(seasonMatchups(scores), 2, 5000, rand.New(rand.NewSource(1)))
	if err != nil {
		t.Fatal(err)
	}
	if p := outcomes[4].PlaceDistribution[0]; p != 0 {
		t.Errorf("team 4 P(1st) = %f, want 0", p)
	}
}

func TestSimulateSeasonOutcomes_IgnoresWeeksAfterThroughWeek(t *testing.T) {
	scores := [][]float64{
		{150, 100, 90, 50},
		{150, 100, 90, 50},
		{10, 100, 90, 50},
	}
	outcomes, err := SimulateSeasonOutcomes(seasonMatchups(scores), 2, 1000, rand.New(rand.NewSource(1)))
	if err != nil {
		t.Fatal(err)
	}
	assertDistribution(t, "win distribution", outcomes[1].WinDistribution, 3)
	if p := outcomes[1].WinDistribution[2]; p != 1 {
		t.Errorf("team 1 P(2 wins) through week 2 = %f, want 1", p)
	}
}

func TestSimulateSeasonOutcomes_EmptySchedule(t *testing.T) {
	outcomes, err := SimulateSeasonOutcomes(nil, 1, 100, rand.New(rand.NewSource(1)))
	if err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 0 {
		t.Errorf("got %d outcomes, want 0", len(outcomes))
	}
}
