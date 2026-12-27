package tradeeval_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"testing"
	"time"

	"backend/internal/tradeeval"
)

func f(v float64) *float64 { return &v }

func ppr(v float64) tradeeval.Projection {
	return tradeeval.Projection{PPR: f(v), HalfPPR: f(v), Std: f(v)}
}

func pl(id uint, slot int, eligible ...int) tradeeval.Player {
	return tradeeval.Player{ID: id, LineupSlotID: slot, EligibleSlotIDs: eligible}
}

var (
	now      = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	captured = time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
)

// Slots: QB, RB, WR, FLEX, two bench, one IR. Roster limit is 6.
var smallSlots = map[int]int{0: 1, 2: 1, 4: 1, 23: 1, 20: 2, 21: 1}

func teamA() tradeeval.Team {
	return tradeeval.Team{ID: 1, Players: []tradeeval.Player{
		pl(11, 0, 0, 20, 21), pl(12, 2, 2, 23, 20, 21), pl(13, 4, 4, 23, 20, 21),
		pl(14, 20, 2, 23, 20, 21), pl(15, 20, 4, 23, 20, 21), pl(17, 23, 2, 23, 20, 21),
		pl(16, 21, 2, 23, 20, 21),
	}}
}

func teamB() tradeeval.Team {
	return tradeeval.Team{ID: 2, Players: []tradeeval.Player{
		pl(21, 0, 0, 20, 21), pl(22, 2, 2, 23, 20, 21), pl(23, 4, 4, 23, 20, 21),
		pl(24, 20, 2, 23, 20, 21), pl(25, 20, 4, 23, 20, 21), pl(26, 23, 4, 23, 20, 21),
	}}
}

func allProjected(v float64, ids ...uint) map[uint]tradeeval.Projection {
	out := map[uint]tradeeval.Projection{}
	for _, id := range ids {
		out[id] = ppr(v + float64(id%10))
	}
	return out
}

func baseInput(sendsA, sendsB []uint) tradeeval.Input {
	return tradeeval.Input{
		Request: tradeeval.Request{
			Teams:   [2]tradeeval.Side{{TeamID: 1, Sends: sendsA}, {TeamID: 2, Sends: sendsB}},
			Scoring: tradeeval.ScoringPPR,
		},
		SlotCounts: smallSlots,
		Teams:      []tradeeval.Team{teamA(), teamB()},
		Weeks: []tradeeval.Week{{
			Week: 15, CapturedAt: &captured,
			Points: allProjected(10, 11, 12, 13, 14, 15, 16, 17, 21, 22, 23, 24, 25, 26),
		}},
		Now: now,
	}
}

func starter(t *testing.T, l *tradeeval.LineupResult, slot string) uint {
	t.Helper()
	for _, s := range l.Starters {
		if s.Slot == slot && s.PlayerID != nil {
			return *s.PlayerID
		}
	}
	return 0
}

func TestUnevenTradeNeedsDrop(t *testing.T) {
	in := baseInput([]uint{12}, []uint{22, 24})
	res, err := tradeeval.Evaluate(in)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	a, b := res.Teams[0], res.Teams[1]
	if !reflect.DeepEqual(a.Receives, []uint{22, 24}) || !reflect.DeepEqual(b.Receives, []uint{12}) {
		t.Errorf("receives = %v / %v", a.Receives, b.Receives)
	}
	if len(a.RosterMoves) != 1 || a.RosterMoves[0].Kind != "drop" || a.RosterMoves[0].Count != 1 {
		t.Errorf("team A moves = %+v, want one drop", a.RosterMoves)
	}
	if len(b.RosterMoves) != 0 {
		t.Errorf("team B moves = %+v, want none", b.RosterMoves)
	}
	wk := res.Weeks[0].Teams[0]
	if wk.Change == nil || wk.Before == nil || wk.After == nil {
		t.Fatalf("week result incomplete: %+v", wk)
	}
	if got := *wk.Change; got != wk.After.Points-wk.Before.Points {
		t.Errorf("change %v != after - before (%v - %v)", got, wk.After.Points, wk.Before.Points)
	}
}

func TestTradedIRPlayer(t *testing.T) {
	// B has a free IR slot, so A's IR player 16 needs no move.
	res, err := tradeeval.Evaluate(baseInput([]uint{16}, nil))
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if m := res.Teams[1].RosterMoves; len(m) != 0 {
		t.Errorf("free IR slot: moves = %+v, want none", m)
	}
	// IR players never start, even with a projection.
	for _, s := range res.Weeks[0].Teams[1].After.Starters {
		if s.PlayerID != nil && *s.PlayerID == 16 {
			t.Error("IR player 16 started")
		}
	}

	// With B's IR slot taken, 16 counts against B's active roster.
	in := baseInput([]uint{16}, nil)
	in.Teams[1].Players = append(in.Teams[1].Players, pl(27, 21, 2, 20, 21))
	res, err = tradeeval.Evaluate(in)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	moves := res.Teams[1].RosterMoves
	want := []string{"ir_full", "drop"}
	if len(moves) != 2 || moves[0].Kind != want[0] || moves[1].Kind != want[1] || moves[1].Count != 1 {
		t.Errorf("full IR: moves = %+v, want ir_full then drop 1", moves)
	}
}

func TestPlayerWithoutProjectionCountsAsZero(t *testing.T) {
	in := baseInput([]uint{12}, []uint{22})
	delete(in.Weeks[0].Points, 22)
	delete(in.Weeks[0].Points, 11) // team A's only QB
	res, err := tradeeval.Evaluate(in)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	a := res.Weeks[0].Teams[0]
	// A missing projection means the player is projected for nothing, so A's
	// only QB starts at 0.0 instead of leaving the slot empty.
	for name, l := range map[string]*tradeeval.LineupResult{"before": a.Before, "after": a.After} {
		var qb *tradeeval.Starter
		for i := range l.Starters {
			if l.Starters[i].Slot == "QB" {
				qb = &l.Starters[i]
			}
		}
		if qb == nil || qb.PlayerID == nil || *qb.PlayerID != 11 || qb.Points == nil || *qb.Points != 0 {
			t.Errorf("%s: QB starter = %+v, want player 11 at 0 points", name, qb)
		}
	}
	// A projected player still starts ahead of one without a projection.
	if starter(t, a.After, "RB") == 22 {
		t.Error("received player 22 without a projection started over a projected RB")
	}
}

func TestSuperflexTakesQB(t *testing.T) {
	in := baseInput(nil, []uint{21})
	in.SlotCounts = map[int]int{0: 1, 7: 1, 20: 5, 21: 1}
	in.Teams[0].Players[0] = pl(11, 0, 0, 7, 20, 21)
	in.Teams[1].Players[0] = pl(21, 0, 0, 7, 20, 21)
	res, err := tradeeval.Evaluate(in)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	after := res.Weeks[0].Teams[0].After
	if starter(t, after, "QB") == 0 || starter(t, after, "OP") == 0 {
		t.Errorf("team A after = %+v, want both QB and OP filled by QBs", after.Starters)
	}
}

func TestScoringPresets(t *testing.T) {
	for _, tc := range []struct {
		scoring tradeeval.Scoring
		want    float64
	}{{tradeeval.ScoringPPR, 10}, {tradeeval.ScoringHalfPPR, 8}, {tradeeval.ScoringStd, 6}} {
		in := baseInput(nil, []uint{21})
		in.Request.Scoring = tc.scoring
		in.Weeks[0].Points = map[uint]tradeeval.Projection{11: {PPR: f(10), HalfPPR: f(8), Std: f(6)}}
		res, err := tradeeval.Evaluate(in)
		if err != nil {
			t.Fatalf("%s: %v", tc.scoring, err)
		}
		if got := res.Weeks[0].Teams[0].Before.Points; got != tc.want {
			t.Errorf("%s: before points = %v, want %v", tc.scoring, got, tc.want)
		}
	}
}

func TestDeadlineStatus(t *testing.T) {
	later, earlier := now.Add(time.Hour), now.Add(-time.Hour)
	for _, tc := range []struct {
		deadline     *time.Time
		status       string
		hypothetical bool
	}{{&later, "open", false}, {&earlier, "passed", true}, {nil, "unknown", false}} {
		in := baseInput([]uint{12}, nil)
		in.TradeDeadlineAt = tc.deadline
		res, err := tradeeval.Evaluate(in)
		if err != nil {
			t.Fatalf("Evaluate: %v", err)
		}
		if res.TradeDeadline.Status != tc.status || res.TradeDeadline.Hypothetical != tc.hypothetical {
			t.Errorf("deadline %v: got %+v", tc.deadline, res.TradeDeadline)
		}
	}
}

func TestUnaffectedStarterKeepsSlot(t *testing.T) {
	// RB and FLEX tie on points. Before the trade RB=30, FLEX=31. A sends 31
	// and gets 5, whose lower ID would take RB on its own and push 30 to FLEX.
	in := tradeeval.Input{
		Request: tradeeval.Request{
			Teams:   [2]tradeeval.Side{{TeamID: 1, Sends: []uint{31}}, {TeamID: 2, Sends: []uint{5}}},
			Scoring: tradeeval.ScoringPPR,
		},
		SlotCounts: map[int]int{2: 1, 23: 1, 20: 3},
		Teams: []tradeeval.Team{
			{ID: 1, Players: []tradeeval.Player{pl(30, 2, 2, 23, 20), pl(31, 23, 2, 23, 20)}},
			{ID: 2, Players: []tradeeval.Player{pl(5, 2, 2, 23, 20)}},
		},
		Weeks: []tradeeval.Week{{Week: 15, CapturedAt: &captured,
			Points: map[uint]tradeeval.Projection{30: ppr(10), 31: ppr(10), 5: ppr(10)}}},
		Now: now,
	}
	res, err := tradeeval.Evaluate(in)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	a := res.Weeks[0].Teams[0]
	if starter(t, a.Before, "RB") != 30 || starter(t, a.After, "RB") != 30 || starter(t, a.After, "FLEX") != 5 {
		t.Errorf("before %+v after %+v, want 30 kept at RB and 5 at FLEX", a.Before.Starters, a.After.Starters)
	}
}

func TestSlotOrderIsCanonical(t *testing.T) {
	decode := func(s string) map[int]int {
		var raw map[string]int
		if err := json.Unmarshal([]byte(s), &raw); err != nil {
			t.Fatal(err)
		}
		out := map[int]int{}
		for k, v := range raw {
			id, _ := strconv.Atoi(k)
			out[id] = v
		}
		return out
	}
	in1 := baseInput([]uint{12}, []uint{22})
	in1.SlotCounts = decode(`{"0":1,"2":1,"4":1,"23":1,"20":2,"21":1}`)
	in2 := baseInput([]uint{12}, []uint{22})
	in2.SlotCounts = decode(`{"21":1,"23":1,"20":2,"4":1,"2":1,"0":1}`)
	first, err := tradeeval.Evaluate(in1)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	wantSlots := []string{"QB", "RB", "WR", "FLEX"}
	var gotSlots []string
	for _, s := range first.Weeks[0].Teams[0].Before.Starters {
		gotSlots = append(gotSlots, s.Slot)
	}
	if !reflect.DeepEqual(gotSlots, wantSlots) {
		t.Errorf("slot order = %v, want %v", gotSlots, wantSlots)
	}
	for i := 0; i < 20; i++ {
		got, err := tradeeval.Evaluate(in2)
		if err != nil {
			t.Fatalf("Evaluate: %v", err)
		}
		if !reflect.DeepEqual(got, first) {
			t.Fatalf("run %d differs for reordered slot_counts", i)
		}
	}
}

func TestWeekWithoutCapture(t *testing.T) {
	in := baseInput([]uint{12}, []uint{22})
	in.Weeks = append(in.Weeks, tradeeval.Week{Week: 16})
	res, err := tradeeval.Evaluate(in)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if res.EvaluatedWeeks != 1 || res.HorizonWeeks != 2 {
		t.Errorf("evaluated %d of %d, want 1 of 2", res.EvaluatedWeeks, res.HorizonWeeks)
	}
	w16 := res.Weeks[1]
	if w16.Projections != "unavailable" || w16.ProjectionsCapturedAt != nil {
		t.Errorf("week 16 = %+v, want unavailable", w16)
	}
	for _, tw := range w16.Teams {
		if tw.Change != nil || tw.Before != nil || tw.After != nil {
			t.Errorf("week 16 team %d = %+v, want null change and no lineups", tw.TeamID, tw)
		}
	}
	for i, team := range res.Teams {
		if team.TotalChange != *res.Weeks[0].Teams[i].Change {
			t.Errorf("team %d total %v, want week 15 change only", team.TeamID, team.TotalChange)
		}
	}
}

func TestInvalidRequests(t *testing.T) {
	var reqErr *tradeeval.RequestError
	var rosterErr *tradeeval.RosterError
	cases := []struct {
		name   string
		mutate func(in *tradeeval.Input)
		target any
	}{
		{"unknown preset", func(in *tradeeval.Input) { in.Request.Scoring = "ten_ppr" }, &reqErr},
		{"same team", func(in *tradeeval.Input) { in.Request.Teams[1].TeamID = 1 }, &reqErr},
		{"both empty", func(in *tradeeval.Input) { in.Request.Teams[0].Sends = nil }, &reqErr},
		{"player sent twice", func(in *tradeeval.Input) { in.Request.Teams[0].Sends = []uint{12, 12} }, &reqErr},
		{"zero player ID", func(in *tradeeval.Input) { in.Request.Teams[0].Sends = []uint{0} }, &reqErr},
		{"team not in snapshot", func(in *tradeeval.Input) { in.Request.Teams[1].TeamID = 9 }, &rosterErr},
		{"player not on sending team", func(in *tradeeval.Input) { in.Request.Teams[0].Sends = []uint{22} }, &rosterErr},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := baseInput([]uint{12}, nil)
			if tc.name == "both empty" {
				in.Request.Teams[1].Sends = nil
			}
			tc.mutate(&in)
			_, err := tradeeval.Evaluate(in)
			if err == nil || !errors.As(err, tc.target) {
				t.Errorf("err = %v, want %T", err, tc.target)
			}
		})
	}
}
