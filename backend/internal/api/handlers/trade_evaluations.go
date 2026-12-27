package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"backend/internal/database"
	"backend/internal/models"
	"backend/internal/tradeeval"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const tradeEvalMaxBody = 16 << 10

var (
	// tradeEvalSlots caps concurrent evaluations on this public route.
	tradeEvalSlots = make(chan struct{}, 4)
	// tradeEvalTimeout bounds each evaluation, database reads included.
	tradeEvalTimeout = 5 * time.Second
	tradeEvalNow     = time.Now
)

// RosterSnapshotPlayer is one roster member. PlayerID is nil, and Selectable
// false, when the ESPN player has no players row and so can't be traded.
type RosterSnapshotPlayer struct {
	PlayerID   *uint  `json:"playerId"`
	ESPNID     int64  `json:"espnId"`
	Name       string `json:"name"`
	Position   string `json:"position"`
	NFLTeam    string `json:"nflTeam"`
	Slot       string `json:"slot"`
	Selectable bool   `json:"selectable"`
}

type RosterSnapshotTeam struct {
	TeamID  uint                   `json:"teamId"`
	Name    string                 `json:"name"`
	Players []RosterSnapshotPlayer `json:"players"`
}

// RosterSnapshotResponse is the latest roster snapshot, with the canonical
// player IDs that trade evaluations take.
type RosterSnapshotResponse struct {
	Season     int                  `json:"season"`
	CapturedAt time.Time            `json:"capturedAt"`
	Teams      []RosterSnapshotTeam `json:"teams"`
}

type TradeEvaluationHorizon struct {
	Status    string `json:"status"`
	FirstWeek int    `json:"firstWeek"`
	LastWeek  int    `json:"lastWeek"`
}

type TradeEvaluationTeam struct {
	tradeeval.TeamResult
	Name string `json:"name"`
}

type TradeEvaluationResponse struct {
	LeagueID          uint                   `json:"leagueId"`
	Season            int                    `json:"season"`
	Scoring           string                 `json:"scoring"`
	ProjectionCompany string                 `json:"projectionCompany"`
	RosterCapturedAt  time.Time              `json:"rosterCapturedAt"`
	Horizon           TradeEvaluationHorizon `json:"horizon"`
	TradeDeadline     tradeeval.Deadline     `json:"tradeDeadline"`
	Teams             []TradeEvaluationTeam  `json:"teams"`
	Weeks             []tradeeval.WeekResult `json:"weeks"`
	EvaluatedWeeks    int                    `json:"evaluatedWeeks"`
	HorizonWeeks      int                    `json:"horizonWeeks"`
}

type tradeEvaluationRequest struct {
	Scoring string `json:"scoring"`
	Teams   []struct {
		TeamID uint   `json:"teamId"`
		Sends  []uint `json:"sends"`
	} `json:"teams"`
}

// snapshotRoster is the latest snapshot joined to players and teams. The GET
// and POST both read it, so the IDs one returns are the IDs the other checks.
type snapshotRoster struct {
	snap      *models.EspnRosterSnapshot
	teams     []models.SnapshotTeam
	players   map[int64]models.Player // by ESPN ID
	teamNames map[uint]string
	teamESPN  map[uint]uint // teams.espn_id by teams.id
}

func loadSnapshotRoster(db *gorm.DB, leagueID uint) (*snapshotRoster, error) {
	snap, err := models.LatestRosterSnapshot(db, leagueID)
	if err != nil || snap == nil {
		return nil, err
	}
	teams, err := snap.DecodeRosters()
	if err != nil {
		return nil, err
	}
	var espnIDs []int64
	teamIDs := make([]uint, 0, len(teams))
	for _, t := range teams {
		teamIDs = append(teamIDs, t.TeamID)
		for _, p := range t.Players {
			espnIDs = append(espnIDs, p.ESPNID)
		}
	}
	players, err := models.GetPlayersByESPNIDs(db, espnIDs)
	if err != nil {
		return nil, err
	}
	var rows []models.Team
	if err := db.Select("id", "name", "espn_id").Where("id IN ?", teamIDs).Find(&rows).Error; err != nil {
		return nil, err
	}
	names := make(map[uint]string, len(rows))
	espn := make(map[uint]uint, len(rows))
	for _, r := range rows {
		names[r.ID], espn[r.ID] = r.Name, r.ESPNID
	}
	return &snapshotRoster{snap: snap, teams: teams, players: players, teamNames: names, teamESPN: espn}, nil
}

// GetRosterSnapshot returns the league's latest roster snapshot.
func GetRosterSnapshot(c *gin.Context) {
	leagueID, ok := parseLeagueID(c)
	if !ok {
		return
	}
	roster, err := loadSnapshotRoster(database.DB.WithContext(c.Request.Context()), leagueID)
	if err != nil {
		slog.Error("Failed to load roster snapshot", "error", err, "league_id", leagueID)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load roster snapshot"})
		return
	}
	if roster == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "No roster snapshot for this league"})
		return
	}
	resp := RosterSnapshotResponse{Season: roster.snap.Season, CapturedAt: roster.snap.CapturedAt.UTC(),
		Teams: make([]RosterSnapshotTeam, 0, len(roster.teams))}
	for _, t := range roster.teams {
		team := RosterSnapshotTeam{TeamID: t.TeamID, Name: roster.teamNames[t.TeamID],
			Players: make([]RosterSnapshotPlayer, 0, len(t.Players))}
		for _, sp := range t.Players {
			p := RosterSnapshotPlayer{ESPNID: sp.ESPNID, Slot: tradeeval.SlotName(sp.LineupSlotID)}
			if row, ok := roster.players[sp.ESPNID]; ok {
				id := row.ID
				p.PlayerID, p.Selectable = &id, true
				p.Name, p.Position, p.NFLTeam = row.Name, row.Position, row.Team
			}
			team.Players = append(team.Players, p)
		}
		resp.Teams = append(resp.Teams, team)
	}
	c.JSON(http.StatusOK, resp)
}

// CreateTradeEvaluation compares both teams' best weekly lineups before and
// after the posted trade. It only reads.
func CreateTradeEvaluation(c *gin.Context) {
	leagueID, ok := parseLeagueID(c)
	if !ok {
		return
	}
	select {
	case tradeEvalSlots <- struct{}{}:
		defer func() { <-tradeEvalSlots }()
	default:
		c.Header("Retry-After", "1")
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "Too many trade evaluations in progress"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), tradeEvalTimeout)
	defer cancel()
	fail := func(err error) {
		if ctx.Err() != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "timeout"})
			return
		}
		slog.Error("Failed to evaluate trade", "error", err, "league_id", leagueID)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to evaluate trade"})
	}

	// A context deadline alone cannot interrupt a blocked request-body read.
	// Apply the same deadline to the connection before the slot can be held
	// by a client that never finishes sending its JSON.
	readDeadline, _ := ctx.Deadline()
	if err := http.NewResponseController(c.Writer).SetReadDeadline(readDeadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		fail(err)
		return
	}

	var body tradeEvaluationRequest
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, tradeEvalMaxBody)
	if err := json.NewDecoder(c.Request.Body).Decode(&body); err != nil {
		var readErr net.Error
		if ctx.Err() != nil || (errors.As(err, &readErr) && readErr.Timeout()) {
			c.Header("Connection", "close")
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "timeout"})
			return
		}
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Request body too large"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}
	if len(body.Teams) != 2 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "teams must list exactly two teams"})
		return
	}
	req := tradeeval.Request{Scoring: tradeeval.Scoring(body.Scoring)}
	for i, t := range body.Teams {
		req.Teams[i] = tradeeval.Side{TeamID: t.TeamID, Sends: t.Sends}
	}
	if err := tradeeval.ValidateRequest(req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	db := database.DB.WithContext(ctx)
	roster, err := loadSnapshotRoster(db, leagueID)
	if err != nil {
		fail(err)
		return
	}
	if roster == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "No roster snapshot for this league"})
		return
	}
	snap := roster.snap
	season := strconv.Itoa(snap.Season)
	now := tradeEvalNow().UTC()
	horizon, err := models.EvaluationHorizon(db, season, snap.FinalScoringWeek, now)
	if err != nil {
		fail(err)
		return
	}
	if horizon.Status == models.HorizonScheduleUnavailable {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "schedule_unavailable", "week": horizon.FirstWeek})
		return
	}

	in := tradeeval.Input{Request: req, TradeDeadlineAt: snap.TradeDeadlineAt, Now: now}
	if in.SlotCounts, in.Teams, in.Weeks, err = evaluationInputs(db, roster, season, horizon); err != nil {
		fail(err)
		return
	}

	res, err := tradeeval.Evaluate(in)
	var reqErr *tradeeval.RequestError
	var rosterErr *tradeeval.RosterError
	switch {
	case errors.As(err, &reqErr):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	case errors.As(err, &rosterErr):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return
	case err != nil:
		fail(err)
		return
	}

	resp := TradeEvaluationResponse{
		LeagueID: leagueID, Season: snap.Season, Scoring: string(req.Scoring),
		ProjectionCompany: playerProjectionCompany, RosterCapturedAt: snap.CapturedAt.UTC(),
		Horizon:       TradeEvaluationHorizon{Status: string(horizon.Status), FirstWeek: horizon.FirstWeek, LastWeek: horizon.LastWeek},
		TradeDeadline: res.TradeDeadline, Weeks: res.Weeks,
		EvaluatedWeeks: res.EvaluatedWeeks, HorizonWeeks: res.HorizonWeeks,
	}
	for _, t := range res.Teams {
		resp.Teams = append(resp.Teams, TradeEvaluationTeam{TeamResult: t, Name: roster.teamNames[t.TeamID]})
	}
	c.JSON(http.StatusOK, resp)
}

// evaluationInputs converts the snapshot roster to evaluator teams and loads
// the latest projection capture for each horizon week. Weeks are empty unless
// the horizon is OK. The trade evaluation and team projections both use it.
func evaluationInputs(db *gorm.DB, roster *snapshotRoster, season string, horizon models.Horizon) (
	slotCounts map[int]int, teams []tradeeval.Team, weeks []tradeeval.Week, err error) {
	if slotCounts, err = roster.snap.DecodeSlotCounts(); err != nil {
		return nil, nil, nil, err
	}
	idBySleeper := map[string]uint{}
	teams = make([]tradeeval.Team, 0, len(roster.teams))
	for _, t := range roster.teams {
		team := tradeeval.Team{ID: t.TeamID, Players: make([]tradeeval.Player, 0, len(t.Players))}
		for _, sp := range t.Players {
			p := tradeeval.Player{LineupSlotID: sp.LineupSlotID, EligibleSlotIDs: sp.EligibleSlotIDs}
			if row, ok := roster.players[sp.ESPNID]; ok {
				p.ID = row.ID
				if row.SleeperID != "" {
					idBySleeper[row.SleeperID] = row.ID
				}
			}
			team.Players = append(team.Players, p)
		}
		teams = append(teams, team)
	}

	if horizon.Status == models.HorizonOK {
		captures, err := models.LatestCapturesByWeek(db, season, horizon.FirstWeek, horizon.LastWeek, playerProjectionCompany)
		if err != nil {
			return nil, nil, nil, err
		}
		captureIDs := make([]int64, 0, len(captures))
		for _, wc := range captures {
			captureIDs = append(captureIDs, wc.ID)
		}
		sleeperIDs := make([]string, 0, len(idBySleeper))
		for id := range idBySleeper {
			sleeperIDs = append(sleeperIDs, id)
		}
		points, err := models.ProjectionsForCaptures(db, captureIDs, playerProjectionCompany, sleeperIDs)
		if err != nil {
			return nil, nil, nil, err
		}
		for week := horizon.FirstWeek; week <= horizon.LastWeek; week++ {
			w := tradeeval.Week{Week: week}
			if wc, ok := captures[week]; ok {
				at := wc.CapturedAt.UTC()
				w.CapturedAt, w.Points = &at, map[uint]tradeeval.Projection{}
				for sleeperID, pp := range points[wc.ID] {
					w.Points[idBySleeper[sleeperID]] = tradeeval.Projection{PPR: pp.PtsPPR, HalfPPR: pp.PtsHalfPPR, Std: pp.PtsStd}
				}
			}
			weeks = append(weeks, w)
		}
	}
	return slotCounts, teams, weeks, nil
}
