package simulation

import (
	"backend/internal/database"
	"backend/internal/models"
)

// GetSeasonExpectedWinsRankings returns teams ranked by various metrics
type SeasonRankings struct {
	ByExpectedWins []models.SeasonExpectedWins `json:"by_expected_wins"`
	ByActualWins   []models.SeasonExpectedWins `json:"by_actual_wins"`
	ByLuck         []models.SeasonExpectedWins `json:"by_luck"`     // Most lucky teams first
	ByUnlucky      []models.SeasonExpectedWins `json:"by_unlucky"`  // Most unlucky teams first
	ByStrength     []models.SeasonExpectedWins `json:"by_strength"` // Hardest schedule first
}

func GetSeasonExpectedWinsRankings(leagueID uint, year uint) (*SeasonRankings, error) {
	db := database.DB

	rankings := &SeasonRankings{}

	// By Expected Wins
	err := db.Where("league_id = ? AND year = ?", leagueID, year).
		Preload("Team").
		Order("expected_wins DESC, total_points_for DESC").
		Find(&rankings.ByExpectedWins).Error
	if err != nil {
		return nil, err
	}

	// By Actual Wins
	err = db.Where("league_id = ? AND year = ?", leagueID, year).
		Preload("Team").
		Order("actual_wins DESC, total_points_for DESC").
		Find(&rankings.ByActualWins).Error
	if err != nil {
		return nil, err
	}

	// By Luck (positive luck = over-performed)
	err = db.Where("league_id = ? AND year = ?", leagueID, year).
		Preload("Team").
		Order("(actual_wins - expected_wins) DESC").
		Find(&rankings.ByLuck).Error
	if err != nil {
		return nil, err
	}

	// By Unlucky (negative luck = under-performed)
	err = db.Where("league_id = ? AND year = ?", leagueID, year).
		Preload("Team").
		Order("(actual_wins - expected_wins) ASC").
		Find(&rankings.ByUnlucky).Error
	if err != nil {
		return nil, err
	}

	// By Strength of Schedule
	err = db.Where("league_id = ? AND year = ?", leagueID, year).
		Preload("Team").
		Order("strength_of_schedule DESC").
		Find(&rankings.ByStrength).Error
	if err != nil {
		return nil, err
	}

	return rankings, nil
}

// CalculateLeagueLuckDistribution calculates how much luck affected the league
type LuckDistribution struct {
	TotalLuckVariance    float64 `json:"total_luck_variance"`    // How much luck affected outcomes
	MostLuckyTeam        string  `json:"most_lucky_team"`        // Team name
	MostLuckyLuck        float64 `json:"most_lucky_luck"`        // Luck value
	MostUnluckyTeam      string  `json:"most_unlucky_team"`      // Team name
	MostUnluckyLuck      float64 `json:"most_unlucky_luck"`      // Luck value
	LuckRange            float64 `json:"luck_range"`             // Difference between most/least lucky
	PlayoffLuckImpact    int     `json:"playoff_luck_impact"`    // Teams that made playoffs due to luck
	AverageLuckMagnitude float64 `json:"average_luck_magnitude"` // Average absolute luck value
}

func CalculateLeagueLuckDistribution(leagueID uint, year uint) (*LuckDistribution, error) {
	db := database.DB

	var seasonRecords []models.SeasonExpectedWins
	err := db.Where("league_id = ? AND year = ?", leagueID, year).
		Preload("Team").
		Find(&seasonRecords).Error
	if err != nil {
		return nil, err
	}

	if len(seasonRecords) == 0 {
		return &LuckDistribution{}, nil
	}

	distribution := &LuckDistribution{}

	// Calculate luck on-demand for each team (actual_wins - expected_wins)
	firstLuck := float64(seasonRecords[0].ActualWins) - seasonRecords[0].ExpectedWins
	maxLuck := firstLuck
	minLuck := firstLuck
	maxLuckTeam := seasonRecords[0].Team.Owner
	minLuckTeam := seasonRecords[0].Team.Owner

	var luckSum, luckSumAbs float64

	for _, record := range seasonRecords {
		luck := float64(record.ActualWins) - record.ExpectedWins
		luckSum += luck
		luckSumAbs += abs(luck)

		if luck > maxLuck {
			maxLuck = luck
			if record.Team != nil {
				maxLuckTeam = record.Team.Owner
			}
		}

		if luck < minLuck {
			minLuck = luck
			if record.Team != nil {
				minLuckTeam = record.Team.Owner
			}
		}
	}

	// Calculate variance
	mean := luckSum / float64(len(seasonRecords))
	var variance float64
	for _, record := range seasonRecords {
		luck := float64(record.ActualWins) - record.ExpectedWins
		diff := luck - mean
		variance += diff * diff
	}
	variance /= float64(len(seasonRecords))

	distribution.TotalLuckVariance = variance
	distribution.MostLuckyTeam = maxLuckTeam
	distribution.MostLuckyLuck = maxLuck
	distribution.MostUnluckyTeam = minLuckTeam
	distribution.MostUnluckyLuck = minLuck
	distribution.LuckRange = maxLuck - minLuck
	distribution.AverageLuckMagnitude = luckSumAbs / float64(len(seasonRecords))

	// TODO: Calculate playoff luck impact by comparing expected wins standings to actual playoff teams

	return distribution, nil
}


// Helper function for absolute value
func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}
