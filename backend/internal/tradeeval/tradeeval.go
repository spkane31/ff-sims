// Package tradeeval compares both teams' best weekly lineups before and after
// a trade. It reads nothing from the database: the caller passes the roster
// snapshot, the projections for each week and the current time.
package tradeeval

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"backend/internal/lineup"
)

// Scoring selects which Sleeper total a projection is read from.
type Scoring string

const (
	ScoringPPR     Scoring = "ppr"
	ScoringHalfPPR Scoring = "half_ppr"
	ScoringStd     Scoring = "std"
)

// Valid reports whether s is a supported preset.
func (s Scoring) Valid() bool {
	return s == ScoringPPR || s == ScoringHalfPPR || s == ScoringStd
}

// ESPN lineup slot IDs with special roles.
const (
	SlotBench = 20
	SlotIR    = 21
)

// slotNames follows espn-api's POSITION_MAP for lineup slot IDs.
var slotNames = map[int]string{
	0: "QB", 1: "TQB", 2: "RB", 3: "RB/WR", 4: "WR", 5: "WR/TE", 6: "TE", 7: "OP",
	8: "DT", 9: "DE", 10: "LB", 11: "DL", 12: "CB", 13: "S", 14: "DB", 15: "DP",
	16: "D/ST", 17: "K", 18: "P", 19: "HC", 20: "BE", 21: "IR", 23: "FLEX", 24: "ER", 25: "Rookie",
}

// SlotName returns the display name of an ESPN lineup slot ID.
func SlotName(id int) string {
	if name, ok := slotNames[id]; ok {
		return name
	}
	return "SLOT_" + strconv.Itoa(id)
}

// isStartingSlot reports whether players in slot id score for the team. IDs
// 0-19 are positions and 23 is FLEX; bench, IR and the reserve slots above
// them do not score.
func isStartingSlot(id int) bool {
	return (id >= 0 && id <= 19) || id == 23
}

// Side is one team in the trade and the players it sends.
type Side struct {
	TeamID uint
	Sends  []uint // players.id
}

// Request is the trade to evaluate.
type Request struct {
	Teams   [2]Side
	Scoring Scoring
}

// Player is one roster member from the snapshot. ID is players.id, or 0 when
// the ESPN player has no players row; such a player counts toward the roster
// but can't be traded or projected.
type Player struct {
	ID              uint
	LineupSlotID    int
	EligibleSlotIDs []int
}

// Team is one team's roster from the snapshot. ID is teams.id.
type Team struct {
	ID      uint
	Players []Player
}

// Projection holds a player's three Sleeper totals for a week.
type Projection struct {
	PPR, HalfPPR, Std *float64
}

func (p Projection) points(s Scoring) *float64 {
	switch s {
	case ScoringHalfPPR:
		return p.HalfPPR
	case ScoringStd:
		return p.Std
	default:
		return p.PPR
	}
}

// Week is one week of the horizon. CapturedAt is nil when no capture exists
// for the week; Points is keyed by players.id, and a missing entry means the
// player has no projection.
type Week struct {
	Week       int
	CapturedAt *time.Time
	Points     map[uint]Projection
}

// Input is everything Evaluate needs.
type Input struct {
	Request         Request
	SlotCounts      map[int]int // ESPN lineup slot ID -> count
	Teams           []Team
	Weeks           []Week
	TradeDeadlineAt *time.Time
	Now             time.Time
}

// RequestError means the request itself is malformed (HTTP 400).
type RequestError struct{ Msg string }

func (e *RequestError) Error() string { return e.Msg }

// RosterError means the request doesn't match the roster snapshot (HTTP 422).
type RosterError struct{ Msg string }

func (e *RosterError) Error() string { return e.Msg }

// Deadline is the trade deadline status at evaluation time.
type Deadline struct {
	Status       string     `json:"status"` // open, passed or unknown
	DeadlineAt   *time.Time `json:"deadlineAt"`
	Hypothetical bool       `json:"hypothetical"`
}

// RosterMove is a change a team must make for the trade to be legal.
// Kind "ir_full" counts received IR players that don't fit the team's free IR
// slots and so take active roster spots; "drop" counts players to cut to get
// back to the roster limit.
type RosterMove struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

// TeamResult summarises the trade for one team.
type TeamResult struct {
	TeamID      uint         `json:"teamId"`
	Sends       []uint       `json:"sends"`
	Receives    []uint       `json:"receives"`
	RosterMoves []RosterMove `json:"rosterMoves"`
	TotalChange float64      `json:"totalChange"` // over evaluated weeks only
}

// Starter is one starting slot. PlayerID and Points are nil for an empty slot.
type Starter struct {
	Slot     string   `json:"slot"`
	PlayerID *uint    `json:"playerId"`
	Points   *float64 `json:"points"`
}

// LineupResult is a team's best lineup for one week. Unprojected lists the
// roster's players, outside IR, who had no projection and so couldn't start.
type LineupResult struct {
	Points      float64   `json:"points"`
	Starters    []Starter `json:"starters"`
	Unprojected []uint    `json:"unprojected"`
}

// TeamWeek is one team's result for one week. Change, Before and After are
// nil when the week has no projections.
type TeamWeek struct {
	TeamID uint          `json:"teamId"`
	Change *float64      `json:"change"`
	Before *LineupResult `json:"before,omitempty"`
	After  *LineupResult `json:"after,omitempty"`
}

// WeekResult is both teams' results for one week.
type WeekResult struct {
	Week                  int         `json:"week"`
	Projections           string      `json:"projections"` // available or unavailable
	ProjectionsCapturedAt *time.Time  `json:"projectionsCapturedAt"`
	Teams                 [2]TeamWeek `json:"teams"`
}

// Result is the evaluation.
type Result struct {
	TradeDeadline  Deadline      `json:"tradeDeadline"`
	Teams          [2]TeamResult `json:"teams"`
	Weeks          []WeekResult  `json:"weeks"`
	EvaluatedWeeks int           `json:"evaluatedWeeks"`
	HorizonWeeks   int           `json:"horizonWeeks"`
}

// Evaluate checks the request against the snapshot and returns both teams'
// weekly lineups before and after the trade.
func Evaluate(in Input) (Result, error) {
	req := in.Request
	if err := ValidateRequest(req); err != nil {
		return Result{}, err
	}
	teams := make(map[uint]Team, len(in.Teams))
	for _, t := range in.Teams {
		teams[t.ID] = t
	}
	var before [2]Team
	var sent [2]map[uint]Player
	for i, side := range req.Teams {
		t, ok := teams[side.TeamID]
		if !ok {
			return Result{}, &RosterError{Msg: fmt.Sprintf("team %d is not in the roster snapshot", side.TeamID)}
		}
		before[i] = t
		onRoster := make(map[uint]Player, len(t.Players))
		for _, p := range t.Players {
			if p.ID != 0 {
				onRoster[p.ID] = p
			}
		}
		sent[i] = make(map[uint]Player, len(side.Sends))
		for _, id := range side.Sends {
			p, ok := onRoster[id]
			if !ok {
				return Result{}, &RosterError{Msg: fmt.Sprintf("player %d is not on team %d's roster", id, side.TeamID)}
			}
			sent[i][id] = p
		}
	}

	var after [2]Team
	for i := range before {
		other := 1 - i
		after[i] = Team{ID: before[i].ID}
		for _, p := range before[i].Players {
			if _, gone := sent[i][p.ID]; !gone || p.ID == 0 {
				after[i].Players = append(after[i].Players, p)
			}
		}
		for _, id := range req.Teams[other].Sends {
			after[i].Players = append(after[i].Players, sent[other][id])
		}
	}

	slots := startingSlots(in.SlotCounts)
	res := Result{
		TradeDeadline: deadline(in.TradeDeadlineAt, in.Now),
		Weeks:         make([]WeekResult, 0, len(in.Weeks)),
		HorizonWeeks:  len(in.Weeks),
	}
	var totals [2]int64 // thousandths
	for i := range res.Teams {
		other := 1 - i
		res.Teams[i] = TeamResult{
			TeamID:      req.Teams[i].TeamID,
			Sends:       sortedIDs(req.Teams[i].Sends),
			Receives:    sortedIDs(req.Teams[other].Sends),
			RosterMoves: rosterMoves(in.SlotCounts, before[i], req.Teams[i].Sends, sent[other], req.Teams[other].Sends),
		}
	}

	for _, wk := range in.Weeks {
		wr := WeekResult{Week: wk.Week, Projections: "unavailable"}
		for i := range wr.Teams {
			wr.Teams[i].TeamID = req.Teams[i].TeamID
		}
		if wk.CapturedAt == nil {
			res.Weeks = append(res.Weeks, wr)
			continue
		}
		captured := *wk.CapturedAt
		wr.Projections, wr.ProjectionsCapturedAt = "available", &captured
		for i := range wr.Teams {
			b, bAssign, err := best(slots, before[i], wk.Points, req.Scoring, nil)
			if err != nil {
				return Result{}, err
			}
			a, _, err := best(slots, after[i], wk.Points, req.Scoring, bAssign)
			if err != nil {
				return Result{}, err
			}
			change := milli(a.Points) - milli(b.Points)
			totals[i] += change
			c := float64(change) / 1000
			wr.Teams[i].Change, wr.Teams[i].Before, wr.Teams[i].After = &c, b, a
		}
		res.EvaluatedWeeks++
		res.Weeks = append(res.Weeks, wr)
	}
	for i := range res.Teams {
		res.Teams[i].TotalChange = float64(totals[i]) / 1000
	}
	return res, nil
}

// ValidateRequest checks the request's shape without the roster snapshot.
func ValidateRequest(req Request) error {
	if !req.Scoring.Valid() {
		return &RequestError{Msg: fmt.Sprintf("unknown scoring %q: use ppr, half_ppr or std", req.Scoring)}
	}
	if req.Teams[0].TeamID == 0 || req.Teams[1].TeamID == 0 {
		return &RequestError{Msg: "both team IDs are required"}
	}
	if req.Teams[0].TeamID == req.Teams[1].TeamID {
		return &RequestError{Msg: "a trade needs two different teams"}
	}
	if len(req.Teams[0].Sends) == 0 && len(req.Teams[1].Sends) == 0 {
		return &RequestError{Msg: "at least one team must send a player"}
	}
	seen := map[uint]bool{}
	for _, side := range req.Teams {
		for _, id := range side.Sends {
			if id == 0 {
				return &RequestError{Msg: "player IDs must be positive"}
			}
			if seen[id] {
				return &RequestError{Msg: fmt.Sprintf("player %d is sent more than once", id)}
			}
			seen[id] = true
		}
	}
	return nil
}

// startingSlots lists the starting slots in ascending ESPN slot ID order,
// each repeated by its count. The optimizer breaks ties by slot order, so a
// fixed order keeps results the same for the same league settings.
func startingSlots(counts map[int]int) []int {
	ids := make([]int, 0, len(counts))
	for id, n := range counts {
		if n > 0 && isStartingSlot(id) {
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	var slots []int
	for _, id := range ids {
		for n := 0; n < counts[id]; n++ {
			slots = append(slots, id)
		}
	}
	return slots
}

// best returns the team's best lineup. Players in an IR slot never start
// (Sean's decision, 2026-12-14), and players without a projection for the
// selected scoring are left out and listed as unprojected.
func best(slots []int, t Team, points map[uint]Projection, scoring Scoring, previous []lineup.Assignment) (*LineupResult, []lineup.Assignment, error) {
	in := lineup.Input{Slots: make([]lineup.Slot, len(slots)), Previous: previous}
	for i, id := range slots {
		in.Slots[i] = lineup.Slot(SlotName(id))
	}
	out := &LineupResult{Starters: make([]Starter, len(slots)), Unprojected: []uint{}}
	byID := map[int64]float64{}
	for _, p := range t.Players {
		if p.ID == 0 || p.LineupSlotID == SlotIR {
			continue
		}
		proj, ok := points[p.ID]
		var v *float64
		if ok {
			v = proj.points(scoring)
		}
		if v == nil {
			out.Unprojected = append(out.Unprojected, p.ID)
			continue
		}
		var eligible []lineup.Slot
		for _, id := range p.EligibleSlotIDs {
			if isStartingSlot(id) {
				eligible = append(eligible, lineup.Slot(SlotName(id)))
			}
		}
		in.Players = append(in.Players, lineup.Player{ID: int64(p.ID), Eligible: eligible, Points: *v})
		byID[int64(p.ID)] = *v
	}
	sort.Slice(out.Unprojected, func(i, j int) bool { return out.Unprojected[i] < out.Unprojected[j] })

	l, err := lineup.Optimize(in)
	if err != nil {
		return nil, nil, fmt.Errorf("team %d lineup: %w", t.ID, err)
	}
	out.Points = l.Points
	for i, a := range l.Assignments {
		out.Starters[i].Slot = string(a.Slot)
		if a.PlayerID != 0 {
			id := uint(a.PlayerID)
			pts := byID[a.PlayerID]
			out.Starters[i].PlayerID, out.Starters[i].Points = &id, &pts
		}
	}
	return out, l.Assignments, nil
}

// rosterMoves returns the moves team t must make after sending sends and
// receiving the players in received. The roster limit is every slot but IR.
// A received IR player takes a free IR slot if there is one, otherwise an
// active spot.
func rosterMoves(counts map[int]int, t Team, sends []uint, received map[uint]Player, receivedOrder []uint) []RosterMove {
	limit := 0
	for id, n := range counts {
		if id != SlotIR {
			limit += n
		}
	}
	gone := make(map[uint]bool, len(sends))
	for _, id := range sends {
		gone[id] = true
	}
	active, ir := 0, 0
	for _, p := range t.Players {
		if p.ID != 0 && gone[p.ID] {
			continue
		}
		if p.LineupSlotID == SlotIR {
			ir++
		} else {
			active++
		}
	}
	overflow := 0
	for _, id := range receivedOrder {
		if received[id].LineupSlotID != SlotIR {
			active++
		} else if ir < counts[SlotIR] {
			ir++
		} else {
			overflow++
			active++
		}
	}
	moves := []RosterMove{}
	if overflow > 0 {
		moves = append(moves, RosterMove{Kind: "ir_full", Count: overflow})
	}
	if active > limit {
		moves = append(moves, RosterMove{Kind: "drop", Count: active - limit})
	}
	return moves
}

func deadline(at *time.Time, now time.Time) Deadline {
	if at == nil {
		return Deadline{Status: "unknown"}
	}
	d := at.UTC()
	if now.Before(d) {
		return Deadline{Status: "open", DeadlineAt: &d}
	}
	return Deadline{Status: "passed", DeadlineAt: &d, Hypothetical: true}
}

func milli(v float64) int64 { return int64(math.Round(v * 1000)) }

func sortedIDs(ids []uint) []uint {
	out := append([]uint{}, ids...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
