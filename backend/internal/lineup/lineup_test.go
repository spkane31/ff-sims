package lineup_test

import (
	"math"
	"math/rand"
	"reflect"
	"slices"
	"testing"

	"backend/internal/lineup"
)

func slots(names ...string) []lineup.Slot {
	out := make([]lineup.Slot, len(names))
	for i, n := range names {
		out[i] = lineup.Slot(n)
	}
	return out
}

func p(id int64, points float64, eligible ...string) lineup.Player {
	return lineup.Player{ID: id, Points: points, Eligible: slots(eligible...)}
}

// a builds the expected assignments from alternating slot, player ID pairs.
func a(pairs ...any) []lineup.Assignment {
	out := make([]lineup.Assignment, 0, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, lineup.Assignment{
			Slot:     lineup.Slot(pairs[i].(string)),
			PlayerID: int64(pairs[i+1].(int)),
		})
	}
	return out
}

func TestOptimize(t *testing.T) {
	cases := []struct {
		name   string
		in     lineup.Input
		want   []lineup.Assignment
		points float64
		filled int
	}{
		{
			// analysis/tests/test_suggestions.py: test_optimal_lineup_fills_slots_by_projection
			name: "python parity: QB and two WRs",
			in: lineup.Input{
				Slots: slots("QB", "WR", "WR"),
				Players: []lineup.Player{
					p(1, 20, "QB"), p(2, 18, "QB"),
					p(3, 12, "WR"), p(4, 10, "WR"), p(5, 8, "WR"),
				},
			},
			want:   a("QB", 1, "WR", 3, "WR", 4),
			points: 42, filled: 3,
		},
		{
			// analysis/tests/test_suggestions.py: test_flex_and_superflex_take_the_best_remaining
			name: "python parity: flex and superflex",
			in: lineup.Input{
				Slots: slots("QB", "WR", "FLEX", "OP"),
				Players: []lineup.Player{
					p(1, 20, "QB", "OP"), p(2, 18, "QB", "OP"),
					p(3, 12, "WR", "FLEX", "OP"), p(4, 10, "WR", "FLEX", "OP"), p(5, 8, "WR", "FLEX", "OP"),
				},
			},
			want:   a("QB", 1, "WR", 3, "FLEX", 4, "OP", 2),
			points: 60, filled: 4,
		},
		{
			name: "multi-position player moves to where the roster needs them",
			in: lineup.Input{
				Slots:   slots("RB", "WR"),
				Players: []lineup.Player{p(1, 20, "RB", "WR"), p(2, 15, "RB"), p(3, 5, "WR")},
			},
			want:   a("RB", 2, "WR", 1),
			points: 35, filled: 2,
		},
		{
			name: "2QB leaves the second QB slot empty without a second QB",
			in: lineup.Input{
				Slots:   slots("QB", "QB"),
				Players: []lineup.Player{p(1, 25, "QB", "OP"), p(4, 19, "RB", "FLEX", "OP")},
			},
			want:   a("QB", 1, "QB", 0),
			points: 25, filled: 1,
		},
		{
			name: "superflex takes the RB when there is no second QB",
			in: lineup.Input{
				Slots:   slots("QB", "OP"),
				Players: []lineup.Player{p(1, 25, "QB", "OP"), p(4, 19, "RB", "FLEX", "OP")},
			},
			want:   a("QB", 1, "OP", 4),
			points: 44, filled: 2,
		},
		{
			name: "flex tie goes to the lower ID in the earlier slot",
			in: lineup.Input{
				Slots:   slots("RB", "FLEX"),
				Players: []lineup.Player{p(7, 10, "RB", "FLEX"), p(5, 10, "RB", "FLEX")},
			},
			want:   a("RB", 5, "FLEX", 7),
			points: 20, filled: 2,
		},
		{
			name: "repeated slots are ordered by ID",
			in: lineup.Input{
				Slots:   slots("RB", "RB"),
				Players: []lineup.Player{p(9, 14, "RB"), p(4, 11, "RB")},
			},
			want:   a("RB", 4, "RB", 9),
			points: 25, filled: 2,
		},
		{
			name: "an empty slot sorts after a filled one",
			in: lineup.Input{
				Slots:   slots("RB", "FLEX"),
				Players: []lineup.Player{p(5, 10, "RB", "FLEX")},
			},
			want:   a("RB", 5, "FLEX", 0),
			points: 10, filled: 1,
		},
		{
			name: "a slot with no available player stays empty and others sit",
			in: lineup.Input{
				Slots:   slots("QB", "K"),
				Players: []lineup.Player{p(1, 20, "QB"), p(2, 30, "RB"), p(3, 9)},
			},
			want:   a("QB", 1, "K", 0),
			points: 20, filled: 1,
		},
		{
			name: "an explicit zero fills a slot rather than leaving it empty",
			in: lineup.Input{
				Slots:   slots("QB", "K"),
				Players: []lineup.Player{p(1, 20, "QB"), p(2, 0, "K")},
			},
			want:   a("QB", 1, "K", 2),
			points: 20, filled: 2,
		},
		{
			name: "a negative projection loses to an empty slot",
			in: lineup.Input{
				Slots:   slots("QB", "D/ST"),
				Players: []lineup.Player{p(1, 20, "QB"), p(2, -1.5, "D/ST")},
			},
			want:   a("QB", 1, "D/ST", 0),
			points: 20, filled: 1,
		},
		{
			name: "a projection just below zero loses to an empty slot",
			in: lineup.Input{
				Slots:   slots("QB", "D/ST"),
				Players: []lineup.Player{p(1, 20, "QB"), p(2, -0.0004, "D/ST")},
			},
			want:   a("QB", 1, "D/ST", 0),
			points: 20, filled: 1,
		},
		{
			name: "filling a slot outranks retention",
			// Keeping player 10 at RB would leave FLEX empty, so 10 moves to
			// FLEX to make room for the zero-point RB.
			in: lineup.Input{
				Slots:    slots("RB", "FLEX"),
				Players:  []lineup.Player{p(10, 15, "RB", "FLEX"), p(20, 0, "RB")},
				Previous: a("RB", 10, "FLEX", 0),
			},
			want:   a("RB", 20, "FLEX", 10),
			points: 15, filled: 2,
		},
		{
			name: "fractional points decide",
			in: lineup.Input{
				Slots:   slots("WR"),
				Players: []lineup.Player{p(1, 10.0004, "WR"), p(2, 10.0016, "WR")},
			},
			want:   a("WR", 2),
			points: 10.002, filled: 1,
		},
		{
			name: "points within half a thousandth tie and report the rounded total",
			in: lineup.Input{
				Slots:   slots("WR"),
				Players: []lineup.Player{p(1, 10.0001, "WR"), p(2, 10.0004, "WR")},
			},
			want:   a("WR", 1),
			points: 10, filled: 1,
		},
		{
			name: "retention keeps a player in their pre-trade slot",
			in: lineup.Input{
				Slots:    slots("RB", "RB", "FLEX"),
				Players:  []lineup.Player{p(10, 15, "RB", "FLEX"), p(30, 12, "RB", "FLEX"), p(40, 12, "RB", "FLEX")},
				Previous: a("RB", 10, "RB", 11, "FLEX", 30),
			},
			want:   a("RB", 10, "RB", 40, "FLEX", 30),
			points: 39, filled: 3,
		},
		{
			name: "without a pre-trade lineup the same roster sorts by ID",
			in: lineup.Input{
				Slots:   slots("RB", "RB", "FLEX"),
				Players: []lineup.Player{p(10, 15, "RB", "FLEX"), p(30, 12, "RB", "FLEX"), p(40, 12, "RB", "FLEX")},
			},
			want:   a("RB", 10, "RB", 30, "FLEX", 40),
			points: 39, filled: 3,
		},
		{
			name: "retention never outweighs points",
			in: lineup.Input{
				Slots:    slots("FLEX"),
				Players:  []lineup.Player{p(30, 12, "FLEX"), p(40, 12.5, "FLEX")},
				Previous: a("FLEX", 30),
			},
			want:   a("FLEX", 40),
			points: 12.5, filled: 1,
		},
		{
			name: "pilot league shape: 2QB with a TE in FLEX",
			in: lineup.Input{
				Slots: slots("QB", "QB", "RB", "RB", "WR", "WR", "TE", "FLEX", "D/ST", "K"),
				Players: []lineup.Player{
					p(1, 22, "QB"), p(2, 18, "QB"), p(3, 12, "QB"),
					p(11, 16, "RB", "FLEX"), p(12, 9, "RB", "FLEX"), p(13, 6, "RB", "FLEX"),
					p(21, 15, "WR", "FLEX"), p(22, 13, "WR", "FLEX"), p(23, 7, "WR", "FLEX"),
					p(31, 11, "TE", "FLEX"), p(32, 10, "TE", "FLEX"),
					p(41, 6, "D/ST"), p(51, 8, "K"),
				},
			},
			want:   a("QB", 1, "QB", 2, "RB", 11, "RB", 12, "WR", 21, "WR", 22, "TE", 31, "FLEX", 32, "D/ST", 41, "K", 51),
			points: 128, filled: 10,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := lineup.Optimize(c.in)
			if err != nil {
				t.Fatalf("unexpected error %v", err)
			}
			if !reflect.DeepEqual(got.Assignments, c.want) {
				t.Errorf("expected %v, got %v", c.want, got.Assignments)
			}
			if math.Abs(got.Points-c.points) > 1e-9 {
				t.Errorf("expected %v points, got %v", c.points, got.Points)
			}
			if got.Filled != c.filled {
				t.Errorf("expected %d filled, got %d", c.filled, got.Filled)
			}
		})
	}
}

func TestOptimizeRejectsInvalidPlayers(t *testing.T) {
	cases := []struct {
		name    string
		players []lineup.Player
	}{
		{"duplicate ID", []lineup.Player{p(1, 10, "QB"), p(1, 12, "QB")}},
		{"zero ID", []lineup.Player{p(0, 10, "QB")}},
		{"negative ID", []lineup.Player{p(-3, 10, "QB")}},
		{"NaN points", []lineup.Player{p(1, math.NaN(), "QB")}},
		{"infinite points", []lineup.Player{p(1, math.Inf(1), "QB")}},
		// 3e15 points overflows the integer weights and used to start the 5-point player.
		{"points too large", []lineup.Player{p(1, 3e15, "QB"), p(2, 5, "QB")}},
		{"points too negative", []lineup.Player{p(1, -3e15, "QB")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := lineup.Optimize(lineup.Input{Slots: slots("QB"), Players: c.players}); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

// TestOptimizeMatchesExhaustiveSearch checks the solver and tie-breaks against
// every possible lineup on small random rosters. Points are drawn from a few
// values, including zero and negatives, so ties are common.
func TestOptimizeMatchesExhaustiveSearch(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	types := []string{"QB", "RB", "WR", "FLEX", "OP"}
	for iter := 0; iter < 500; iter++ {
		var in lineup.Input
		for i := 0; i < 1+r.Intn(5); i++ {
			in.Slots = append(in.Slots, lineup.Slot(types[r.Intn(len(types))]))
		}
		ids := r.Perm(20)
		for k := 0; k < r.Intn(8); k++ {
			var eligible []string
			for _, ty := range types {
				if r.Intn(2) == 0 {
					eligible = append(eligible, ty)
				}
			}
			in.Players = append(in.Players, p(int64(ids[k]+1), float64(r.Intn(6)-1)/2, eligible...))
		}
		if r.Intn(2) == 0 {
			for _, s := range in.Slots {
				in.Previous = append(in.Previous, lineup.Assignment{Slot: s, PlayerID: int64(r.Intn(21))})
			}
		}
		got, err := lineup.Optimize(in)
		if err != nil {
			t.Fatalf("roster %d: unexpected error %v", iter, err)
		}
		if want := exhaustive(in); !reflect.DeepEqual(got.Assignments, want) {
			t.Fatalf("roster %d: input %+v: expected %v, got %v", iter, in, want, got.Assignments)
		}
	}
}

// exhaustive tries every lineup and applies Optimize's ranking directly:
// players below zero never start, then rounded points, then filled slots, then retained slots, then IDs in slot
// order with an empty slot last.
func exhaustive(in lineup.Input) []lineup.Assignment {
	type score struct{ milli, filled, retained int64 }
	retained := func(id int64, s lineup.Slot) bool {
		for _, prev := range in.Previous {
			if prev.PlayerID == id && prev.Slot == s {
				return true
			}
		}
		return false
	}
	idsLess := func(x, y []lineup.Assignment) bool {
		for i := range x {
			a, b := x[i].PlayerID, y[i].PlayerID
			if a == 0 {
				a = math.MaxInt64
			}
			if b == 0 {
				b = math.MaxInt64
			}
			if a != b {
				return a < b
			}
		}
		return false
	}
	better := func(x score, xa []lineup.Assignment, y score, ya []lineup.Assignment) bool {
		if x.milli != y.milli {
			return x.milli > y.milli
		}
		if x.filled != y.filled {
			return x.filled > y.filled
		}
		if x.retained != y.retained {
			return x.retained > y.retained
		}
		return idsLess(xa, ya)
	}

	var best []lineup.Assignment
	var bestScore score
	cur := make([]lineup.Assignment, len(in.Slots))
	used := map[int64]bool{}
	var walk func(i int, sc score)
	walk = func(i int, sc score) {
		if i == len(in.Slots) {
			if best == nil || better(sc, cur, bestScore, best) {
				best, bestScore = append([]lineup.Assignment(nil), cur...), sc
			}
			return
		}
		cur[i] = lineup.Assignment{Slot: in.Slots[i]}
		walk(i+1, sc)
		for _, pl := range in.Players {
			if used[pl.ID] || pl.Points < 0 || !slices.Contains(pl.Eligible, in.Slots[i]) {
				continue
			}
			next := score{sc.milli + int64(math.Round(pl.Points*1000)), sc.filled + 1, sc.retained}
			if retained(pl.ID, in.Slots[i]) {
				next.retained++
			}
			used[pl.ID] = true
			cur[i] = lineup.Assignment{Slot: in.Slots[i], PlayerID: pl.ID}
			walk(i+1, next)
			used[pl.ID] = false
		}
		cur[i] = lineup.Assignment{Slot: in.Slots[i]}
	}
	walk(0, score{})
	return best
}
