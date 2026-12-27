package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"backend/internal/models"

	"github.com/gin-gonic/gin"
)

func getTeamProjections(t *testing.T, path string) (int, TeamProjectionsResponse) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/leagues/:leagueId/team-projections", GetTeamProjections)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	var resp TeamProjectionsResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal %s: %v", w.Body.String(), err)
		}
	}
	return w.Code, resp
}

// points returns week's projected points by team ESPN ID; nil means no projection.
func projectedByESPN(t *testing.T, resp TeamProjectionsResponse, week int) map[uint]*float64 {
	t.Helper()
	espn := map[uint]uint{}
	for _, team := range resp.Teams {
		espn[team.TeamID] = team.ESPNID
	}
	for _, w := range resp.Weeks {
		if w.Week == week {
			out := map[uint]*float64{}
			for _, team := range w.Teams {
				out[espn[team.TeamID]] = team.Points
			}
			return out
		}
	}
	t.Fatalf("week %d missing from %+v", week, resp.Weeks)
	return nil
}

func TestTeamProjections(t *testing.T) {
	db := newTradeEvalTestDB(t)

	// League 1's scoring has no reception points, so it defaults to Standard.
	code, resp := getTeamProjections(t, "/leagues/1/team-projections")
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if resp.Scoring != "std" || resp.ProjectionCompany != "rotowire" || resp.Horizon.FirstWeek != 15 || resp.Horizon.LastWeek != 16 {
		t.Errorf("response header = %+v, want std, rotowire, weeks 15-16", resp)
	}
	if !resp.RosterCapturedAt.Equal(tradeEvalTestNow.Add(-time.Hour)) || resp.FinalScoringWeek != 16 {
		t.Errorf("roster time %v, final week %d", resp.RosterCapturedAt, resp.FinalScoringWeek)
	}
	got := projectedByESPN(t, resp, 15)
	// Team 1: QB 101 (20-2) plus the better RB, 102 (12-2). Team 2: QB 201 (18-2) and RB 202 (15-2).
	if got[1] == nil || *got[1] != 28 || got[2] == nil || *got[2] != 29 {
		t.Errorf("week 15 = %v, want 28 and 29", got)
	}
	if week16 := projectedByESPN(t, resp, 16); week16[1] != nil || week16[2] != nil {
		t.Errorf("week 16 has no capture, got %v", week16)
	}

	// An explicit preset overrides the league's.
	if _, resp := getTeamProjections(t, "/leagues/1/team-projections?scoring=ppr"); resp.Scoring != "ppr" ||
		*projectedByESPN(t, resp, 15)[1] != 32 {
		t.Errorf("ppr override = %+v", resp)
	}

	// A league scoring a full point per reception (ESPN stat 53) defaults to PPR.
	if err := db.Model(&models.EspnRosterSnapshot{}).Where("league_id = 2").
		Update("scoring_items", json.RawMessage(`[{"statId":53,"points":1}]`)).Error; err != nil {
		t.Fatalf("update scoring: %v", err)
	}
	if code, resp := getTeamProjections(t, "/leagues/2/team-projections"); code != http.StatusOK || resp.Scoring != "ppr" {
		t.Errorf("league 2: status %d, scoring %q, want 200 and ppr", code, resp.Scoring)
	}

	if code, _ := getTeamProjections(t, "/leagues/1/team-projections?scoring=bogus"); code != http.StatusBadRequest {
		t.Errorf("bogus scoring: status %d, want 400", code)
	}
	if code, _ := getTeamProjections(t, "/leagues/3/team-projections"); code != http.StatusNotFound {
		t.Errorf("no snapshot: status %d, want 404", code)
	}
}

func TestLeagueScoringPreset(t *testing.T) {
	for raw, want := range map[string]string{
		`[]`:                           "std",
		`[{"statId":53,"points":0.5}]`: "half_ppr",
		`[{"statId":53,"points":1},{"statId":4,"points":4}]`: "ppr",
		`[{"statId":53,"points":0.75}]`:                      "ppr", // nearest preset
		`not json`:                                           "ppr",
	} {
		if got := string(leagueScoringPreset(json.RawMessage(raw))); got != want {
			t.Errorf("%s: got %s, want %s", raw, got, want)
		}
	}
}
