package models

import (
	"time"

	"gorm.io/gorm"
)

// WeeklyExpectedWins stores expected wins calculations for each team, week, and year
type WeeklyExpectedWins struct {
	ID        uint           `json:"id" gorm:"primarykey"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`
	DeletedAt gorm.DeletedAt `json:"-" gorm:"index"`

	// Identifiers
	TeamID   uint `json:"team_id" gorm:"index:idx_team_week_year,unique"`
	Week     uint `json:"week" gorm:"index:idx_team_week_year,unique;index:idx_league_week_year"`
	Year     uint `json:"year" gorm:"index:idx_team_week_year,unique;index:idx_league_week_year"`
	LeagueID uint `json:"league_id" gorm:"index:idx_league_week_year"`

	// Expected wins data
	ExpectedWins         float64 `json:"expected_wins"`          // Cumulative expected wins through this week
	WeeklyExpectedWins   float64 `json:"weekly_expected_wins"`   // Expected wins for just this week (≤ 1)
	ExpectedLosses       float64 `json:"expected_losses"`        // Cumulative expected losses through this week
	WeeklyExpectedLosses float64 `json:"weekly_expected_losses"` // Expected losses for just this week (≤ 1)

	// Actual performance
	ActualWins      int  `json:"actual_wins"`       // Cumulative actual wins through this week
	ActualLosses    int  `json:"actual_losses"`     // Cumulative actual losses through this week
	WeeklyActualWin bool `json:"weekly_actual_win"` // Did they win this week

	// Metrics
	StrengthOfSchedule   float64 `json:"strength_of_schedule"` // Average opponent strength
	WeeklyWinProbability float64 `json:"weekly_win_probability"`

	// Season-to-date distributions from the joint schedule simulation:
	// WinDistribution[w] is P(w wins), PlaceDistribution[p] is P(place p+1).
	WinDistribution   []float64 `json:"win_distribution,omitempty" gorm:"serializer:json;type:jsonb"`
	PlaceDistribution []float64 `json:"place_distribution,omitempty" gorm:"serializer:json;type:jsonb"`

	// Performance context
	TeamScore         float64 `json:"team_score"`
	OpponentScore     float64 `json:"opponent_score"`
	OpponentTeamID    uint    `json:"opponent_team_id"`
	PointDifferential float64 `json:"point_differential"` // TeamScore - OpponentScore

	// Relationships
	Team         *Team   `json:"team,omitempty"`
	OpponentTeam *Team   `json:"opponent_team,omitempty" gorm:"foreignKey:OpponentTeamID"`
	League       *League `json:"-"`
}

// WinLuck calculates luck as actual wins minus expected wins
func (w *WeeklyExpectedWins) WinLuck() float64 {
	return float64(w.ActualWins) - w.ExpectedWins
}

// GetWeeklyExpectedWinsData returns all weekly expected wins for a league, year, and specific week
func GetWeeklyExpectedWinsData(db *gorm.DB, leagueID uint, year uint, week uint) ([]WeeklyExpectedWins, error) {
	var results []WeeklyExpectedWins
	err := db.Where("league_id = ? AND year = ? AND week = ?", leagueID, year, week).
		Preload("Team").
		Preload("OpponentTeam").
		Order("expected_wins DESC").
		Find(&results).Error
	return results, err
}

// GetAllWeeklyExpectedWins returns all weekly expected wins for a league and year (all weeks)
func GetAllWeeklyExpectedWins(db *gorm.DB, leagueID uint, year uint) ([]WeeklyExpectedWins, error) {
	var results []WeeklyExpectedWins
	err := db.Where("league_id = ? AND year = ?", leagueID, year).
		Preload("Team").
		Preload("OpponentTeam").
		Order("week ASC, expected_wins DESC").
		Find(&results).Error
	return results, err
}

// GetTeamWeeklyProgression returns all weekly expected wins for a specific team and year
func GetTeamWeeklyProgression(db *gorm.DB, teamID uint, year uint) ([]WeeklyExpectedWins, error) {
	var results []WeeklyExpectedWins
	err := db.Where("team_id = ? AND year = ?", teamID, year).
		Preload("Team").
		Preload("OpponentTeam").
		Order("week ASC").
		Find(&results).Error
	return results, err
}
