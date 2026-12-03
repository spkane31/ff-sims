// Package lineup picks the best legal starting lineup for one team and one
// week. It knows nothing about positions or platforms: the caller names the
// slot types and says which slots each player may fill.
package lineup

import (
	"fmt"
	"math"
	"sort"
)

// Slot is a starting slot type, e.g. "QB", "RB", "FLEX", "OP".
type Slot string

// Player is a candidate starter with a usable projection for the week.
type Player struct {
	ID       int64   // players.id
	Eligible []Slot  // slot types this player may fill
	Points   float64 // selected scoring total; callers leave out players with no projection
}

// Assignment places one player in one slot. PlayerID 0 means the slot is empty.
type Assignment struct {
	Slot     Slot
	PlayerID int64
}

// Input describes one lineup decision.
type Input struct {
	Slots    []Slot       // league slot order, one entry per slot (two RBs = "RB", "RB")
	Players  []Player     // every rostered player with a usable projection this week
	Previous []Assignment // pre-trade lineup; nil when computing the pre-trade lineup
}

// Lineup is the chosen starting lineup.
type Lineup struct {
	Assignments []Assignment // one per entry in Input.Slots, same order
	Points      float64      // sum of Points over filled slots
	Filled      int
}

// Optimize returns the best legal lineup. Lineups are compared by total
// points (rounded to thousandths), then by filled slots, then by how many
// players keep a pre-trade slot of the same type. Remaining ties go to the
// lineup with the smallest player IDs read in slot order, where an empty slot
// sorts after a filled one. A player projected below zero loses to an empty
// slot, because points rank ahead of filled slots.
func Optimize(in Input) (Lineup, error) {
	seen := make(map[int64]bool, len(in.Players))
	for _, pl := range in.Players {
		if pl.ID <= 0 {
			return Lineup{}, fmt.Errorf("lineup: invalid player ID %d", pl.ID)
		}
		if seen[pl.ID] {
			return Lineup{}, fmt.Errorf("lineup: duplicate player ID %d", pl.ID)
		}
		if math.IsNaN(pl.Points) || math.IsInf(pl.Points, 0) {
			return Lineup{}, fmt.Errorf("lineup: player %d has invalid points %v", pl.ID, pl.Points)
		}
		seen[pl.ID] = true
	}

	// Candidates in ID order, so the slot-by-slot pass below tries lower IDs first.
	players := append([]Player(nil), in.Players...)
	sort.Slice(players, func(i, j int) bool { return players[i].ID < players[j].ID })

	retained := make(map[int64]map[Slot]bool)
	for _, prev := range in.Previous {
		if prev.PlayerID == 0 {
			continue
		}
		if retained[prev.PlayerID] == nil {
			retained[prev.PlayerID] = make(map[Slot]bool)
		}
		retained[prev.PlayerID][prev.Slot] = true
	}

	// One integer weight per slot-player pair folds the three ranked levels
	// together: points dominate, then the filled bonus (at most S in total),
	// then the retention bonus (at most S in total). A pair with weight <= 0
	// is never better than leaving the slot empty, so it is not allowed.
	S := int64(len(in.Slots))
	w := make([][]int64, len(in.Slots))
	for i, slot := range in.Slots {
		w[i] = make([]int64, len(players))
		for j, pl := range players {
			if !eligible(pl, slot) {
				continue
			}
			wt := int64(math.Round(pl.Points*1000))*(S+1)*(S+1) + (S + 1)
			if retained[pl.ID][slot] {
				wt++
			}
			if wt > 0 {
				w[i][j] = wt
			}
		}
	}

	used := make([]bool, len(players))
	target := best(w, 0, used)
	out := Lineup{Assignments: make([]Assignment, len(in.Slots))}
	for i, slot := range in.Slots {
		out.Assignments[i] = Assignment{Slot: slot}
		for j := range players {
			if used[j] || w[i][j] == 0 {
				continue
			}
			used[j] = true
			if w[i][j]+best(w, i+1, used) == target {
				target -= w[i][j]
				out.Assignments[i].PlayerID = players[j].ID
				out.Points += players[j].Points
				out.Filled++
				break
			}
			used[j] = false
		}
	}
	return out, nil
}

func eligible(pl Player, slot Slot) bool {
	for _, s := range pl.Eligible {
		if s == slot {
			return true
		}
	}
	return false
}

// best returns the maximum total weight for slots from..end using players not
// yet used. A zero weight means the pair is not allowed, which scores the
// same as leaving the slot empty.
func best(w [][]int64, from int, used []bool) int64 {
	var cols []int
	for j, u := range used {
		if !u {
			cols = append(cols, j)
		}
	}
	rows := w[from:]
	if len(rows) == 0 || len(cols) == 0 {
		return 0
	}
	// Pad with one empty column per slot, so every slot can be assigned.
	n, m := len(rows), len(cols)+len(rows)
	cost := make([][]int64, n)
	for i := range rows {
		cost[i] = make([]int64, m)
		for k, j := range cols {
			cost[i][k] = -rows[i][j]
		}
	}
	return -hungarian(cost)
}

// hungarian returns the minimum-cost assignment of every row to a distinct
// column, for an n x m matrix with n <= m.
func hungarian(a [][]int64) int64 {
	n, m := len(a), len(a[0])
	const inf = math.MaxInt64 / 4
	u := make([]int64, n+1)
	v := make([]int64, m+1)
	p := make([]int, m+1)   // p[j]: row (1-based) assigned to column j
	way := make([]int, m+1) // previous column on the augmenting path
	for i := 1; i <= n; i++ {
		p[0] = i
		j0 := 0
		minv := make([]int64, m+1)
		for j := range minv {
			minv[j] = inf
		}
		usedCol := make([]bool, m+1)
		for {
			usedCol[j0] = true
			i0, delta, j1 := p[j0], int64(inf), 0
			for j := 1; j <= m; j++ {
				if usedCol[j] {
					continue
				}
				if cur := a[i0-1][j-1] - u[i0] - v[j]; cur < minv[j] {
					minv[j], way[j] = cur, j0
				}
				if minv[j] < delta {
					delta, j1 = minv[j], j
				}
			}
			for j := 0; j <= m; j++ {
				if usedCol[j] {
					u[p[j]] += delta
					v[j] -= delta
				} else {
					minv[j] -= delta
				}
			}
			j0 = j1
			if p[j0] == 0 {
				break
			}
		}
		for j0 != 0 {
			j1 := way[j0]
			p[j0] = p[j1]
			j0 = j1
		}
	}
	var total int64
	for j := 1; j <= m; j++ {
		if p[j] != 0 {
			total += a[p[j]-1][j-1]
		}
	}
	return total
}
