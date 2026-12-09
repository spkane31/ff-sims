package models

import (
	"time"

	"gorm.io/gorm"
)

// SeasonExpectedWins stores final season totals (calculated from final regular season week)
type SeasonExpectedWins struct {
	ID        uint           `json:"id" gorm:"primarykey"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`
	DeletedAt gorm.DeletedAt `json:"-" gorm:"index"`

	// Identifiers
	TeamID    uint `json:"team_id" gorm:"index:idx_season_team,unique"`
	Year      uint `json:"year" gorm:"index:idx_season_team,unique"`
	LeagueID  uint `json:"league_id"`
	FinalWeek uint `json:"final_week"` // Last regular season week used for calculation

	// Season totals
	ExpectedWins       float64 `json:"expected_wins"`
	ExpectedLosses     float64 `json:"expected_losses"`
	ActualWins         int     `json:"actual_wins"`
	ActualLosses       int     `json:"actual_losses"`
	StrengthOfSchedule float64 `json:"strength_of_schedule"`

	// Performance metrics
	TotalPointsFor       float64 `json:"total_points_for"`
	TotalPointsAgainst   float64 `json:"total_points_against"`
	AveragePointsFor     float64 `json:"average_points_for"`
	AveragePointsAgainst float64 `json:"average_points_against"`

	// Season context
	PlayoffMade   bool `json:"playoff_made"`
	FinalStanding int  `json:"final_standing"`

	// Relationships
	Team   *Team   `json:"team,omitempty"`
	League *League `json:"-"`
}

// WinLuck calculates luck as actual wins minus expected wins
func (s *SeasonExpectedWins) WinLuck() float64 {
	return float64(s.ActualWins) - s.ExpectedWins
}

// GetSeasonExpectedWinsData returns all season expected wins for a league and year
func GetSeasonExpectedWinsData(db *gorm.DB, leagueID uint, year uint) ([]SeasonExpectedWins, error) {
	var results []SeasonExpectedWins
	err := db.Where("league_id = ? AND year = ?", leagueID, year).
		Preload("Team").
		Order("expected_wins DESC").
		Find(&results).Error
	return results, err
}
