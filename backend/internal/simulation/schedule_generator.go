package simulation

import (
	"backend/internal/models"
	"errors"
	"math/rand"
	"time"
)

// ScheduleConfig holds configuration for schedule generation
type ScheduleConfig struct {
	NumTeams       int
	RegularWeeks   int
	PlayoffWeeks   int
	MaxGamesVsTeam int // Maximum games against same opponent (default: 2)
}

// ScheduleGenerator generates fantasy football schedules
type ScheduleGenerator struct {
	config ScheduleConfig
	rand   *rand.Rand
}

// NewScheduleGenerator creates a new schedule generator with the given config
func NewScheduleGenerator(config ScheduleConfig) *ScheduleGenerator {
	if config.MaxGamesVsTeam == 0 {
		config.MaxGamesVsTeam = 2
	}

	return &ScheduleGenerator{
		config: config,
		rand:   rand.New(rand.NewSource(time.Now().UnixNano())),
	}
}

// GenerateRegularSeasonSchedule creates a random schedule with constraints:
// 1. Each team can play another team at most MaxGamesVsTeam times
// 2. No team plays the same opponent in consecutive weeks
// 3. Each team plays exactly one game per week
func (sg *ScheduleGenerator) GenerateRegularSeasonSchedule(teams []models.Team, year uint, leagueID uint) ([]models.Matchup, error) {
	if len(teams)%2 != 0 {
		return nil, errors.New("number of teams must be even for schedule generation")
	}

	if len(teams) < 4 {
		return nil, errors.New("need at least 4 teams for schedule generation")
	}

	numTeams := len(teams)
	totalGamesNeeded := (numTeams * sg.config.RegularWeeks) / 2
	maxPossibleGames := (numTeams * (numTeams - 1) * sg.config.MaxGamesVsTeam) / 2

	if totalGamesNeeded > maxPossibleGames {
		return nil, errors.New("impossible to create schedule with given constraints")
	}

	// Retry the full schedule when early-week pairing choices corner us into an
	// unsolvable state in later weeks (greedy random has no cross-week backtracking).
	const maxScheduleAttempts = 50
	for attempt := 0; attempt < maxScheduleAttempts; attempt++ {
		schedule, err := sg.tryGenerateSchedule(teams, year, leagueID)
		if err == nil {
			return schedule, nil
		}
	}
	return nil, errors.New("failed to generate complete schedule - constraints too restrictive")
}

func (sg *ScheduleGenerator) tryGenerateSchedule(teams []models.Team, year uint, leagueID uint) ([]models.Matchup, error) {
	teamIDs := make([]uint, len(teams))
	for i, team := range teams {
		teamIDs[i] = team.ID
	}

	weeks, err := sg.tryGeneratePairings(teamIDs, sg.config.RegularWeeks)
	if err != nil {
		return nil, err
	}

	var schedule []models.Matchup
	for i, pairs := range weeks {
		week := uint(i + 1)
		gameDate := time.Date(int(year), 9, int(week*7), 13, 0, 0, 0, time.UTC) // Sunday 1 PM
		for _, pair := range pairs {
			schedule = append(schedule, models.Matchup{
				LeagueID:   leagueID,
				Week:       week,
				Year:       year,
				HomeTeamID: pair[0],
				AwayTeamID: pair[1],
				GameDate:   gameDate,
				GameType:   "regular",
				IsPlayoff:  false,
				Completed:  false,
			})
		}
	}
	return schedule, nil
}

// generatePairings draws a random schedule of numWeeks weeks as team ID
// pairs, retrying the whole schedule when greedy week-by-week pairing corners
// itself (it has no cross-week backtracking).
func (sg *ScheduleGenerator) generatePairings(teamIDs []uint, numWeeks int) ([][][2]uint, error) {
	const maxScheduleAttempts = 50
	for attempt := 0; attempt < maxScheduleAttempts; attempt++ {
		weeks, err := sg.tryGeneratePairings(teamIDs, numWeeks)
		if err == nil {
			return weeks, nil
		}
	}
	return nil, errors.New("failed to generate complete schedule - constraints too restrictive")
}

func (sg *ScheduleGenerator) tryGeneratePairings(teamIDs []uint, numWeeks int) ([][][2]uint, error) {
	weeks := make([][][2]uint, 0, numWeeks)
	gamesPlayed := make(map[[2]uint]int)
	lastOpponent := make(map[uint]uint)

	for week := 1; week <= numWeeks; week++ {
		pairs, err := sg.generateWeekPairs(teamIDs, gamesPlayed, lastOpponent)
		if err != nil {
			return nil, err
		}
		weeks = append(weeks, pairs)
		for _, pair := range pairs {
			gamesPlayed[sg.makeTeamPairKey(pair[0], pair[1])]++
			lastOpponent[pair[0]] = pair[1]
			lastOpponent[pair[1]] = pair[0]
		}
	}
	return weeks, nil
}

// generateWeekPairs pairs every team for a single week as (home, away) IDs.
func (sg *ScheduleGenerator) generateWeekPairs(teamIDs []uint, gamesPlayed map[[2]uint]int, lastOpponent map[uint]uint) ([][2]uint, error) {
	const maxAttempts = 100
	buffer := make([]uint, len(teamIDs))
	pairs := make([][2]uint, 0, len(teamIDs)/2)

	for attempt := 0; attempt < maxAttempts; attempt++ {
		pairs = pairs[:0]
		availableTeams := buffer
		copy(availableTeams, teamIDs)
		sg.shuffleTeams(availableTeams)

		success := true
		for len(availableTeams) >= 2 {
			homeTeamID := availableTeams[0]
			availableTeams = availableTeams[1:]

			validOpponentIndex := -1
			for i, awayTeamID := range availableTeams {
				if sg.canTeamsPlay(homeTeamID, awayTeamID, gamesPlayed, lastOpponent) {
					validOpponentIndex = i
					break
				}
			}

			if validOpponentIndex == -1 {
				// No valid opponent found, try different arrangement
				success = false
				break
			}

			awayTeamID := availableTeams[validOpponentIndex]
			availableTeams = append(availableTeams[:validOpponentIndex], availableTeams[validOpponentIndex+1:]...)
			pairs = append(pairs, [2]uint{homeTeamID, awayTeamID})
		}

		if success && len(availableTeams) == 0 {
			return pairs, nil
		}
	}

	return nil, errors.New("unable to generate valid matchups for week after maximum attempts")
}

// canTeamsPlay checks if two teams can play against each other given constraints
func (sg *ScheduleGenerator) canTeamsPlay(team1ID, team2ID uint, gamesPlayed map[[2]uint]int, lastOpponent map[uint]uint) bool {
	key := sg.makeTeamPairKey(team1ID, team2ID)
	if gamesPlayed[key] >= sg.config.MaxGamesVsTeam {
		return false
	}

	// Check if either team played the other team last week (no back-to-back)
	if lastOpponent[team1ID] == team2ID || lastOpponent[team2ID] == team1ID {
		return false
	}

	return true
}

// makeTeamPairKey creates a consistent key for team pairs (smaller ID first)
func (sg *ScheduleGenerator) makeTeamPairKey(team1ID, team2ID uint) [2]uint {
	if team1ID < team2ID {
		return [2]uint{team1ID, team2ID}
	}
	return [2]uint{team2ID, team1ID}
}

// shuffleTeams randomizes the order of team IDs
func (sg *ScheduleGenerator) shuffleTeams(teams []uint) {
	for i := range teams {
		j := sg.rand.Intn(i + 1)
		teams[i], teams[j] = teams[j], teams[i]
	}
}

// ValidateSchedule checks if a generated schedule meets all constraints
func (sg *ScheduleGenerator) ValidateSchedule(schedule []models.Matchup) error {
	if len(schedule) == 0 {
		return errors.New("empty schedule")
	}

	gamesCount := make(map[[2]uint]int)

	// Track consecutive games for each team
	teamWeekOpponents := make(map[uint]map[uint]uint) // team -> week -> opponent

	for _, match := range schedule {
		key := sg.makeTeamPairKey(match.HomeTeamID, match.AwayTeamID)
		gamesCount[key]++

		if teamWeekOpponents[match.HomeTeamID] == nil {
			teamWeekOpponents[match.HomeTeamID] = make(map[uint]uint)
		}
		if teamWeekOpponents[match.AwayTeamID] == nil {
			teamWeekOpponents[match.AwayTeamID] = make(map[uint]uint)
		}

		teamWeekOpponents[match.HomeTeamID][match.Week] = match.AwayTeamID
		teamWeekOpponents[match.AwayTeamID][match.Week] = match.HomeTeamID
	}

	// Validate max games constraint
	for _, count := range gamesCount {
		if count > sg.config.MaxGamesVsTeam {
			return errors.New("teams played more than maximum allowed games")
		}
	}

	// Validate no back-to-back games constraint
	for _, weekOpponents := range teamWeekOpponents {
		for week := uint(1); week < uint(sg.config.RegularWeeks); week++ {
			thisWeekOpponent, hasThisWeek := weekOpponents[week]
			nextWeekOpponent, hasNextWeek := weekOpponents[week+1]

			if hasThisWeek && hasNextWeek && thisWeekOpponent == nextWeekOpponent {
				return errors.New("team has back-to-back games against same opponent")
			}
		}
	}

	return nil
}

// GeneratePlayoffSchedule creates playoff matchups for top 6 teams
// Week 1 (Wildcard): 3v6, 4v5 (1st and 2nd get bye)
// Week 2 (Semifinals): 1v(lowest seed from week 1), 2v(highest seed from week 1)
// Week 3 (Championship): Winners from week 2
func (sg *ScheduleGenerator) GeneratePlayoffSchedule(teams []models.Team, standings []TeamStanding, year uint, leagueID uint, startWeek uint) ([]models.Matchup, error) {
	if len(standings) < 6 {
		return nil, errors.New("need at least 6 teams for playoffs")
	}

	playoffTeams := standings[:6]

	var schedule []models.Matchup

	// Week 1 - Wildcard Round (seeds 3-6 play)
	wildcardWeek := startWeek
	wildcardMatches := []models.Matchup{
		sg.createPlayoffMatchup(playoffTeams[2].TeamID, playoffTeams[5].TeamID, wildcardWeek, year, leagueID, "wildcard"),
		sg.createPlayoffMatchup(playoffTeams[3].TeamID, playoffTeams[4].TeamID, wildcardWeek, year, leagueID, "wildcard"),
	}
	schedule = append(schedule, wildcardMatches...)

	// Week 2 - Semifinals
	semifinalWeek := startWeek + 1
	// Note: In actual implementation, winners would be determined from previous week
	// For schedule generation, we create placeholders
	semifinalMatches := []models.Matchup{
		sg.createPlayoffMatchup(playoffTeams[0].TeamID, 0, semifinalWeek, year, leagueID, "semifinal"), // 1 seed vs TBD
		sg.createPlayoffMatchup(playoffTeams[1].TeamID, 0, semifinalWeek, year, leagueID, "semifinal"), // 2 seed vs TBD
	}
	schedule = append(schedule, semifinalMatches...)

	// Week 3 - Championship
	championshipWeek := startWeek + 2
	championshipMatch := sg.createPlayoffMatchup(0, 0, championshipWeek, year, leagueID, "championship") // TBD vs TBD
	schedule = append(schedule, championshipMatch)

	return schedule, nil
}

// createPlayoffMatchup creates a single playoff matchup
func (sg *ScheduleGenerator) createPlayoffMatchup(homeTeamID, awayTeamID uint, week uint, year uint, leagueID uint, gameType string) models.Matchup {
	gameDate := time.Date(int(year), 12, int((week-14)*7), 13, 0, 0, 0, time.UTC) // December, Sunday 1 PM

	return models.Matchup{
		LeagueID:   leagueID,
		Week:       week,
		Year:       year,
		HomeTeamID: homeTeamID,
		AwayTeamID: awayTeamID,
		GameDate:   gameDate,
		GameType:   gameType,
		IsPlayoff:  true,
		Completed:  false,
	}
}

// TeamStanding represents a team's position in standings
type TeamStanding struct {
	TeamID      uint
	Wins        int
	Losses      int
	Ties        int
	Points      float64
	PlayoffSeed int
}
