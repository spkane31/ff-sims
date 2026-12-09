package simulation

import (
	"backend/internal/database"
	"backend/internal/models"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestGetSeasonExpectedWinsRankings(t *testing.T) {
	db := setupTestDBForSeason()
	createSeasonTestData(db)

	originalDB := database.DB
	database.DB = db
	defer func() { database.DB = originalDB }()

	// Create some season records first
	seasonRecords := []models.SeasonExpectedWins{
		{TeamID: 1, Year: 2024, LeagueID: 1, ExpectedWins: 8.5, ActualWins: 9},
		{TeamID: 2, Year: 2024, LeagueID: 1, ExpectedWins: 7.2, ActualWins: 6},
		{TeamID: 3, Year: 2024, LeagueID: 1, ExpectedWins: 6.8, ActualWins: 7},
	}

	for _, record := range seasonRecords {
		db.Create(&record)
	}

	rankings, err := GetSeasonExpectedWinsRankings(1, 2024)
	if err != nil {
		t.Fatalf("Failed to get rankings: %v", err)
	}

	// Check expected wins ranking
	if len(rankings.ByExpectedWins) != 3 {
		t.Errorf("Expected 3 teams in expected wins ranking, got %d", len(rankings.ByExpectedWins))
	}
	if rankings.ByExpectedWins[0].TeamID != 1 {
		t.Errorf("Expected team 1 to be first in expected wins, got team %d", rankings.ByExpectedWins[0].TeamID)
	}

	// Check luck ranking
	if len(rankings.ByLuck) != 3 {
		t.Errorf("Expected 3 teams in luck ranking, got %d", len(rankings.ByLuck))
	}
	if rankings.ByLuck[0].TeamID != 1 {
		t.Errorf("Expected team 1 to be luckiest, got team %d", rankings.ByLuck[0].TeamID)
	}
}

func TestCalculateLeagueLuckDistribution(t *testing.T) {
	db := setupTestDBForSeason()
	createSeasonTestData(db)

	originalDB := database.DB
	database.DB = db
	defer func() { database.DB = originalDB }()

	// actual_wins - expected_wins gives luck values: 2.0, -1.5, 0.0
	seasonRecords := []models.SeasonExpectedWins{
		{TeamID: 1, Year: 2024, LeagueID: 1, ActualWins: 9, ExpectedWins: 7.0},
		{TeamID: 2, Year: 2024, LeagueID: 1, ActualWins: 5, ExpectedWins: 6.5},
		{TeamID: 3, Year: 2024, LeagueID: 1, ActualWins: 7, ExpectedWins: 7.0},
	}

	for _, record := range seasonRecords {
		db.Create(&record)
	}

	distribution, err := CalculateLeagueLuckDistribution(1, 2024)
	if err != nil {
		t.Fatalf("Failed to calculate luck distribution: %v", err)
	}

	if distribution.MostLuckyLuck != 2.0 {
		t.Errorf("Expected most lucky luck to be 2.0, got %.1f", distribution.MostLuckyLuck)
	}
	if distribution.MostUnluckyLuck != -1.5 {
		t.Errorf("Expected most unlucky luck to be -1.5, got %.1f", distribution.MostUnluckyLuck)
	}
	if distribution.LuckRange != 3.5 {
		t.Errorf("Expected luck range to be 3.5, got %.1f", distribution.LuckRange)
	}
}

// Helper functions
func setupTestDBForSeason() *gorm.DB {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		panic("failed to connect to test database")
	}

	// Auto-migrate test schemas
	err = db.AutoMigrate(
		&models.League{},
		&models.Team{},
		&models.TeamNameHistory{},
		&models.Matchup{},
		&models.WeeklyExpectedWins{},
		&models.SeasonExpectedWins{},
	)
	if err != nil {
		panic("failed to migrate test database")
	}

	return db
}

func createSeasonTestData(db *gorm.DB) {
	// Create test league
	league := &models.League{ID: 1, Name: "Test League"}
	db.Create(league)

	// Create test teams
	teams := []models.Team{
		{ID: 1, Name: "Team A", Owner: "Owner A", LeagueID: 1, ESPNID: 1},
		{ID: 2, Name: "Team B", Owner: "Owner B", LeagueID: 1, ESPNID: 2},
		{ID: 3, Name: "Team C", Owner: "Owner C", LeagueID: 1, ESPNID: 3},
		{ID: 4, Name: "Team D", Owner: "Owner D", LeagueID: 1, ESPNID: 4},
	}

	for _, team := range teams {
		db.Create(&team)
	}

	// Create completed regular season matchups
	matchups := []models.Matchup{
		{
			ID: 1, LeagueID: 1, Week: 1, Year: 2024,
			HomeTeamID: 1, AwayTeamID: 2,
			HomeTeamFinalScore: 120.5, AwayTeamFinalScore: 95.0,
			Completed: true, IsPlayoff: false, GameType: "NONE", GameDate: time.Now(),
		},
		{
			ID: 2, LeagueID: 1, Week: 2, Year: 2024,
			HomeTeamID: 1, AwayTeamID: 3,
			HomeTeamFinalScore: 110.0, AwayTeamFinalScore: 105.0,
			Completed: true, IsPlayoff: false, GameType: "NONE", GameDate: time.Now(),
		},
	}

	for _, matchup := range matchups {
		db.Create(&matchup)
	}

	// Create some weekly expected wins data
	weeklyData := []models.WeeklyExpectedWins{
		{TeamID: 1, Week: 2, Year: 2024, LeagueID: 1, ExpectedWins: 1.8, ActualWins: 2},
		{TeamID: 2, Week: 2, Year: 2024, LeagueID: 1, ExpectedWins: 0.3, ActualWins: 0},
		{TeamID: 3, Week: 2, Year: 2024, LeagueID: 1, ExpectedWins: 0.2, ActualWins: 0},
	}

	for _, data := range weeklyData {
		db.Create(&data)
	}
}
