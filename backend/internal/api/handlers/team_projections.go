package handlers

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"backend/internal/database"
	"backend/internal/models"
	"backend/internal/tradeeval"

	"github.com/gin-gonic/gin"
)

// espnStatReceptions is ESPN's "Each reception" scoring stat.
const espnStatReceptions = 53

type TeamProjectionsTeam struct {
	TeamID uint   `json:"teamId"`
	ESPNID uint   `json:"espnId"`
	Name   string `json:"name"`
}

// TeamProjectionsResponse is every team's best-lineup projection for each
// remaining week, from the latest roster snapshot and projection captures.
type TeamProjectionsResponse struct {
	LeagueID          uint                      `json:"leagueId"`
	Season            int                       `json:"season"`
	Scoring           string                    `json:"scoring"`
	ProjectionCompany string                    `json:"projectionCompany"`
	RosterCapturedAt  time.Time                 `json:"rosterCapturedAt"`
	FinalScoringWeek  int                       `json:"finalScoringWeek"`
	Horizon           TradeEvaluationHorizon    `json:"horizon"`
	Teams             []TeamProjectionsTeam     `json:"teams"`
	Weeks             []tradeeval.ProjectedWeek `json:"weeks"`
}

// leagueScoringPreset picks the Sleeper preset closest to the league's ESPN
// points per reception. It falls back to PPR when the settings can't be read.
func leagueScoringPreset(raw json.RawMessage) tradeeval.Scoring {
	var items []struct {
		StatID int     `json:"statId"`
		Points float64 `json:"points"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return tradeeval.ScoringPPR
	}
	perReception := 0.0
	for _, item := range items {
		if item.StatID == espnStatReceptions {
			perReception = item.Points
		}
	}
	presets := []struct {
		scoring tradeeval.Scoring
		points  float64
	}{{tradeeval.ScoringPPR, 1}, {tradeeval.ScoringHalfPPR, 0.5}, {tradeeval.ScoringStd, 0}}
	pick := presets[0]
	for _, p := range presets[1:] {
		if math.Abs(perReception-p.points) < math.Abs(perReception-pick.points) {
			pick = p
		}
	}
	return pick.scoring
}

// GetTeamProjections returns each team's projected best lineup for every
// remaining week. The scoring query parameter overrides the league's preset.
func GetTeamProjections(c *gin.Context) {
	leagueID, ok := parseLeagueID(c)
	if !ok {
		return
	}
	scoring := tradeeval.Scoring(c.Query("scoring"))
	if scoring != "" && !scoring.Valid() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "scoring must be ppr, half_ppr or std"})
		return
	}
	select {
	case tradeEvalSlots <- struct{}{}:
		defer func() { <-tradeEvalSlots }()
	default:
		c.Header("Retry-After", "1")
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "Too many evaluations in progress"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), tradeEvalTimeout)
	defer cancel()
	fail := func(err error) {
		if ctx.Err() != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "timeout"})
			return
		}
		slog.Error("Failed to project teams", "error", err, "league_id", leagueID)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to project teams"})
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
	if scoring == "" {
		scoring = leagueScoringPreset(snap.ScoringItems)
	}
	season := strconv.Itoa(snap.Season)
	horizon, err := models.EvaluationHorizon(db, season, snap.FinalScoringWeek, tradeEvalNow().UTC())
	if err != nil {
		fail(err)
		return
	}
	if horizon.Status == models.HorizonScheduleUnavailable {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "schedule_unavailable", "week": horizon.FirstWeek})
		return
	}
	slotCounts, teams, weeks, err := evaluationInputs(db, roster, season, horizon)
	if err != nil {
		fail(err)
		return
	}
	projected, err := tradeeval.Project(slotCounts, teams, weeks, scoring)
	if err != nil {
		fail(err)
		return
	}

	resp := TeamProjectionsResponse{
		LeagueID: leagueID, Season: snap.Season, Scoring: string(scoring),
		ProjectionCompany: playerProjectionCompany, RosterCapturedAt: snap.CapturedAt.UTC(),
		FinalScoringWeek: snap.FinalScoringWeek,
		Horizon:          TradeEvaluationHorizon{Status: string(horizon.Status), FirstWeek: horizon.FirstWeek, LastWeek: horizon.LastWeek},
		Teams:            make([]TeamProjectionsTeam, 0, len(teams)),
		Weeks:            projected,
	}
	for _, t := range teams {
		resp.Teams = append(resp.Teams, TeamProjectionsTeam{TeamID: t.ID, ESPNID: roster.teamESPN[t.ID], Name: roster.teamNames[t.ID]})
	}
	c.JSON(http.StatusOK, resp)
}
