package tradeeval_test

import (
	"testing"

	"backend/internal/tradeeval"
)

func TestProjectMatchesEvaluatorsNoTradeLineups(t *testing.T) {
	in := baseInput([]uint{12}, []uint{22})
	in.Weeks = append(in.Weeks, tradeeval.Week{Week: 16}) // no capture
	res, err := tradeeval.Evaluate(in)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	weeks, err := tradeeval.Project(in.SlotCounts, in.Teams, in.Weeks, tradeeval.ScoringPPR)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	if len(weeks) != 2 || weeks[0].Week != 15 || weeks[1].Week != 16 {
		t.Fatalf("weeks = %+v, want 15 and 16", weeks)
	}
	// Every team's projection is the lineup the evaluator shows as "before".
	for i, team := range weeks[0].Teams {
		before := res.Weeks[0].Teams[i].Before
		if team.TeamID != in.Teams[i].ID || team.Points == nil || *team.Points != before.Points {
			t.Errorf("week 15 team %d = %+v, want team %d at %v", i, team, in.Teams[i].ID, before.Points)
		}
	}
	if weeks[0].Projections != "available" || weeks[0].ProjectionsCapturedAt == nil {
		t.Errorf("week 15 = %+v, want available with a capture time", weeks[0])
	}
	if weeks[1].Projections != "unavailable" || len(weeks[1].Teams) != 2 || weeks[1].Teams[0].Points != nil {
		t.Errorf("week 16 = %+v, want unavailable with null points for both teams", weeks[1])
	}
}

func TestProjectRejectsUnknownScoring(t *testing.T) {
	in := baseInput(nil, nil)
	if _, err := tradeeval.Project(in.SlotCounts, in.Teams, in.Weeks, "bogus"); err == nil {
		t.Error("Project accepted an unknown scoring preset")
	}
}
