package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"backend/internal/database"
	"backend/internal/models"
)

func getSeasonStandings(t *testing.T, year string) []CurrentSeasonStandingResponse {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/leagues/:leagueId/teams/standings/:year", GetCurrentSeasonStandings)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/leagues/1/teams/standings/"+year, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp GetCurrentSeasonStandingsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	return resp.Standings
}

func standingOwners(standings []CurrentSeasonStandingResponse) []string {
	owners := make([]string, 0, len(standings))
	for _, s := range standings {
		owners = append(owners, s.Owner)
	}
	sort.Strings(owners)
	return owners
}

func TestGetCurrentSeasonStandings_OnlyTeamsInThatSeason(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.Team{}, &models.TeamNameHistory{}, &models.Matchup{}, &models.WeeklyExpectedWins{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	original := database.DB
	database.DB = db
	t.Cleanup(func() { database.DB = original })

	// Owner D left the league after 2023 and is hidden from all-time views.
	for _, team := range []models.Team{
		{ID: 1, ESPNID: 1, LeagueID: 1, Name: "A", Owner: "Owner A"},
		{ID: 2, ESPNID: 2, LeagueID: 1, Name: "B", Owner: "Owner B"},
		{ID: 3, ESPNID: 3, LeagueID: 1, Name: "C", Owner: "Owner C"},
		{ID: 4, ESPNID: 4, LeagueID: 1, Name: "D", Owner: "Owner D", Hidden: true},
	} {
		if err := db.Create(&team).Error; err != nil {
			t.Fatalf("create team: %v", err)
		}
	}
	matchup := func(id, year, week, home, away uint, completed bool) models.Matchup {
		return models.Matchup{
			ID: id, LeagueID: 1, Year: year, Week: week, HomeTeamID: home, AwayTeamID: away,
			HomeTeamFinalScore: 100, AwayTeamFinalScore: 90, Completed: completed,
			GameType: "NONE", GameDate: time.Now(),
		}
	}
	for _, m := range []models.Matchup{
		matchup(1, 2023, 1, 1, 4, true),
		matchup(2, 2023, 1, 2, 3, true),
		matchup(3, 2024, 1, 1, 2, true),
		// Team 3 has only an unplayed game in 2024 and still belongs in the table.
		matchup(4, 2024, 2, 3, 1, false),
	} {
		if err := db.Create(&m).Error; err != nil {
			t.Fatalf("create matchup: %v", err)
		}
	}

	if got, want := standingOwners(getSeasonStandings(t, "2023")), []string{"Owner A", "Owner B", "Owner C", "Owner D"}; !equalStrings(got, want) {
		t.Errorf("2023 standings owners = %v, want %v", got, want)
	}
	if got, want := standingOwners(getSeasonStandings(t, "2024")), []string{"Owner A", "Owner B", "Owner C"}; !equalStrings(got, want) {
		t.Errorf("2024 standings owners = %v, want %v", got, want)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
