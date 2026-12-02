package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// Projection capture triggers.
const (
	ProjectionTriggerDailySweep = "daily_sweep"
	ProjectionTriggerPregame    = "pregame"
	ProjectionTriggerManual     = "manual"
)

// Week phases a capture can be taken in, judged against nfl_kickoffs.
const (
	// WeekPhasePregame: the slate is complete and no game has kicked off.
	WeekPhasePregame = "pregame"
	// WeekPhaseInProgress: the slate is complete and some games have kicked
	// off. Rows are replayable only for games whose kickoff follows capture time.
	WeekPhaseInProgress = "in_progress"
	// WeekPhaseFuture: a later week without a complete verified slate. Replay
	// eligibility stays unset until compared with verified kickoffs.
	WeekPhaseFuture = "future"
	// WeekPhaseUnverified: the current or a past week without a complete
	// verified slate. Not published for replay.
	WeekPhaseUnverified = "unverified"
)

// Projection row kinds. An absent player has no row at all.
const (
	ProjectionRowKindProjection   = "projection"
	ProjectionRowKindMetadataOnly = "metadata_only"
)

// NFLTeams are the Sleeper codes of all 32 NFL teams. A week's slate is
// complete only when each has a verified game or a bye.
var NFLTeams = []string{
	"ARI", "ATL", "BAL", "BUF", "CAR", "CHI", "CIN", "CLE",
	"DAL", "DEN", "DET", "GB", "HOU", "IND", "JAX", "KC",
	"LAC", "LAR", "LV", "MIA", "MIN", "NE", "NO", "NYG",
	"NYJ", "PHI", "PIT", "SEA", "SF", "TB", "TEN", "WAS",
}

// NFLKickoff is one team's kickoff for a week. The schedule refresh writes it
// from ESPN and nflverse; Verified means both feeds agree on a set time.
type NFLKickoff struct {
	Season    string    `gorm:"primaryKey;column:season"`
	Week      int       `gorm:"primaryKey;column:week"`
	Team      string    `gorm:"primaryKey;column:team"`
	Opponent  string    `gorm:"column:opponent"`
	KickoffAt time.Time `gorm:"column:kickoff_at"`
	Verified  bool      `gorm:"column:verified"`
	Source    string    `gorm:"column:source"`
	UpdatedAt time.Time `gorm:"column:updated_at;autoUpdateTime"`
}

func (NFLKickoff) TableName() string { return "nfl_kickoffs" }

// NFLTeamBye records that a team is confirmed to have no game in a week.
type NFLTeamBye struct {
	Season    string    `gorm:"primaryKey;column:season"`
	Week      int       `gorm:"primaryKey;column:week"`
	Team      string    `gorm:"primaryKey;column:team"`
	Source    string    `gorm:"column:source"`
	UpdatedAt time.Time `gorm:"column:updated_at;autoUpdateTime"`
}

func (NFLTeamBye) TableName() string { return "nfl_team_byes" }

// NFLScheduleRevision is one version of a team's stored game or bye for a
// week. A new row is written only when the stored row changes, so the latest
// revision at or before a time is what nfl_kickoffs / nfl_team_byes held then.
type NFLScheduleRevision struct {
	ID                uint       `gorm:"primaryKey;column:id"`
	Season            string     `gorm:"column:season"`
	Week              int        `gorm:"column:week"`
	Team              string     `gorm:"column:team"`
	IsBye             bool       `gorm:"column:is_bye"`
	Opponent          string     `gorm:"column:opponent"`
	KickoffAt         *time.Time `gorm:"column:kickoff_at"`
	Verified          bool       `gorm:"column:verified"`
	Source            string     `gorm:"column:source"`
	ESPNKickoffAt     *time.Time `gorm:"column:espn_kickoff_at"`
	ESPNTimeValid     *bool      `gorm:"column:espn_time_valid"`
	NFLverseKickoffAt *time.Time `gorm:"column:nflverse_kickoff_at"`
	NFLverseSHA       string     `gorm:"column:nflverse_sha"`
	ESPNGameID        string     `gorm:"column:espn_game_id"`
	NFLverseGameID    string     `gorm:"column:nflverse_game_id"`
	SleeperGameID     string     `gorm:"column:sleeper_game_id"`
	// FeedsReadAt is when the oldest feed behind this row was read;
	// ObservedAt is when the row took effect.
	FeedsReadAt *time.Time `gorm:"column:feeds_read_at"`
	ObservedAt  time.Time  `gorm:"column:observed_at"`
}

func (NFLScheduleRevision) TableName() string { return "nfl_schedule_revisions" }

// SleeperProjectionCapture is one published projection pull for a week.
type SleeperProjectionCapture struct {
	ID               int64           `gorm:"primaryKey;autoIncrement;column:id"`
	CaptureKey       string          `gorm:"column:capture_key;uniqueIndex"`
	Season           string          `gorm:"column:season"`
	TargetWeek       int             `gorm:"column:target_week"`
	CapturedAt       time.Time       `gorm:"column:captured_at"`
	Source           string          `gorm:"column:source"`
	Trigger          string          `gorm:"column:trigger"`
	WindowKickoffAt  *time.Time      `gorm:"column:window_kickoff_at"`
	WeekPhase        string          `gorm:"column:week_phase"`
	ReplayEligible   *bool           `gorm:"column:replay_eligible"`
	ReplayNote       string          `gorm:"column:replay_note"`
	RowCount         int             `gorm:"column:row_count"`
	CompanyCounts    json.RawMessage `gorm:"column:company_counts;type:jsonb"`
	MissingCompanies json.RawMessage `gorm:"column:missing_companies;type:jsonb"`
	CreatedAt        time.Time       `gorm:"column:created_at;autoCreateTime"`
}

func (SleeperProjectionCapture) TableName() string { return "sleeper_projection_captures" }

// SleeperProjectionCaptureGame records the kickoff cutoff a capture's game was
// judged against. TeamA and TeamB (alphabetical) are set only when the game ID
// matches exactly one verified matchup; only such games can be replay-eligible.
// ReplayEligible is the judgement at capture time and is never rewritten, so
// consumers must use ReplayProjections, which also checks the current schedule.
type SleeperProjectionCaptureGame struct {
	CaptureID       int64      `gorm:"primaryKey;column:capture_id"`
	GameID          string     `gorm:"primaryKey;column:game_id"`
	TeamA           string     `gorm:"column:team_a"`
	TeamB           string     `gorm:"column:team_b"`
	KickoffAt       *time.Time `gorm:"column:kickoff_at"`
	KickoffVerified bool       `gorm:"column:kickoff_verified"`
	ReplayEligible  *bool      `gorm:"column:replay_eligible"`
}

func (SleeperProjectionCaptureGame) TableName() string { return "sleeper_projection_capture_games" }

// SleeperPlayerProjection is one provider's projection for a player in a capture.
type SleeperPlayerProjection struct {
	CaptureID            int64           `gorm:"primaryKey;column:capture_id"`
	SleeperPlayerID      string          `gorm:"primaryKey;column:sleeper_player_id"`
	Company              string          `gorm:"primaryKey;column:company"`
	RowKind              string          `gorm:"column:row_kind"`
	Position             string          `gorm:"column:position"`
	NflTeam              string          `gorm:"column:nfl_team"`
	Opponent             string          `gorm:"column:opponent"`
	GameID               string          `gorm:"column:game_id"`
	ProviderLastModified *time.Time      `gorm:"column:provider_last_modified"`
	PtsPPR               *float64        `gorm:"column:pts_ppr"`
	PtsHalfPPR           *float64        `gorm:"column:pts_half_ppr"`
	PtsStd               *float64        `gorm:"column:pts_std"`
	Stats                json.RawMessage `gorm:"column:stats;type:jsonb"`
}

func (SleeperPlayerProjection) TableName() string { return "sleeper_player_projections" }

// ErrProjectionCompanyRequired is returned when a projection query omits the
// provider, since rows from different companies are not interchangeable.
var ErrProjectionCompanyRequired = errors.New("projection query requires a company")

// replayProjectionsSQL picks, for each matchup, the latest capture with any of
// the company's rows for a game that was replay-eligible at capture time and
// still precedes the kickoff in the current schedule. That kickoff must be
// verified and agreed by both teams. Checking it here, in one statement,
// covers corrections loaded after, or while, a capture was published.
const replayProjectionsSQL = `
WITH ranked AS (
	SELECT g.capture_id, g.game_id,
		ROW_NUMBER() OVER (PARTITION BY g.team_a, g.team_b ORDER BY c.captured_at DESC, c.id DESC) AS rn
	FROM sleeper_projection_capture_games g
	JOIN sleeper_projection_captures c ON c.id = g.capture_id
	JOIN nfl_kickoffs ka ON ka.season = c.season AND ka.week = c.target_week
		AND ka.team = g.team_a AND ka.opponent = g.team_b
	JOIN nfl_kickoffs kb ON kb.season = c.season AND kb.week = c.target_week
		AND kb.team = g.team_b AND kb.opponent = g.team_a
	WHERE c.season = @season AND c.target_week = @week AND c.captured_at < @asOf
		AND g.replay_eligible = @yes
		AND ka.verified = @yes AND kb.verified = @yes
		AND ka.kickoff_at = kb.kickoff_at AND c.captured_at < ka.kickoff_at
		AND EXISTS (
			SELECT 1 FROM sleeper_player_projections x
			WHERE x.capture_id = g.capture_id AND x.game_id = g.game_id
				AND x.company = @company
		)
)
SELECT p.*
FROM ranked r
JOIN sleeper_player_projections p ON p.capture_id = r.capture_id AND p.game_id = r.game_id
WHERE r.rn = 1 AND p.company = @company
ORDER BY p.sleeper_player_id`

// ReplayProjections returns company's rows for season/week as they stood
// before asOf. Each game uses its own latest capture that has rows from
// company and preceded both the kickoff stored with it and the current one, so
// a newer capture taken after an early game, or missing the company, does not
// hide the forecasts an older one holds. Metadata-only rows count: they record
// that the company had no projection, so they clear an older one.
func ReplayProjections(db *gorm.DB, season string, week int, company string, asOf time.Time) ([]SleeperPlayerProjection, error) {
	if company == "" {
		return nil, ErrProjectionCompanyRequired
	}
	var rows []SleeperPlayerProjection
	err := db.Raw(replayProjectionsSQL, map[string]any{
		"season": season, "week": week, "asOf": asOf.UTC(), "yes": true,
		"company": company,
	}).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("replay projections: %w", err)
	}
	return rows, nil
}

const (
	// sweepSpan bounds one daily sweep, including retries. It is shorter than
	// the day between sweeps, so it never reaches the previous one.
	sweepSpan = 12 * time.Hour
	// sweepMaxAge is how long a sweep still says which weeks remain. Sweeps
	// stop after the regular season, so this also retires Week 18.
	sweepMaxAge = 7 * 24 * time.Hour
)

// RemainingProjectionWeeks returns the season and first week with games left,
// based on the latest daily sweep: each sweep captures every remaining week
// and skips weeks that have finished. ok is false when no sweep ran within
// sweepMaxAge of now.
func RemainingProjectionWeeks(db *gorm.DB, now time.Time) (season string, firstWeek int, ok bool, err error) {
	var latest SleeperProjectionCapture
	res := db.Where("trigger = ? AND captured_at >= ?", ProjectionTriggerDailySweep, now.UTC().Add(-sweepMaxAge)).
		Order("captured_at DESC").Limit(1).Find(&latest)
	if res.Error != nil {
		return "", 0, false, fmt.Errorf("find latest projection sweep: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return "", 0, false, nil
	}
	if err := db.Model(&SleeperProjectionCapture{}).
		Select("MIN(target_week)").
		Where("trigger = ? AND season = ? AND captured_at >= ?",
			ProjectionTriggerDailySweep, latest.Season, latest.CapturedAt.UTC().Add(-sweepSpan)).
		Scan(&firstWeek).Error; err != nil {
		return "", 0, false, fmt.Errorf("find first week in latest projection sweep: %w", err)
	}
	return latest.Season, firstWeek, true, nil
}

// LatestPlayerProjection is a player's projection in a week's latest capture.
// PtsPPR is nil when that capture has no PPR projection for the player.
type LatestPlayerProjection struct {
	Week       int       `gorm:"column:week"`
	CapturedAt time.Time `gorm:"column:captured_at"`
	PtsPPR     *float64  `gorm:"column:pts_ppr"`
}

// latestPlayerProjectionsSQL picks each week's latest capture before looking
// for the player, so a projection the company dropped doesn't fall back to an
// older one. The LIMIT 1 subquery runs once per week and uses the index on
// (season, target_week, captured_at).
const latestPlayerProjectionsSQL = `
SELECT c.target_week AS week, c.captured_at, p.pts_ppr
FROM (
	SELECT DISTINCT target_week FROM sleeper_projection_captures
	WHERE season = @season AND target_week >= @firstWeek
) w
JOIN sleeper_projection_captures c ON c.id = (
	SELECT l.id FROM sleeper_projection_captures l
	WHERE l.season = @season AND l.target_week = w.target_week
		AND EXISTS (
			SELECT 1 FROM sleeper_player_projections x
			WHERE x.capture_id = l.id AND x.company = @company
		)
	ORDER BY l.captured_at DESC, l.id DESC
	LIMIT 1
)
LEFT JOIN sleeper_player_projections p ON p.capture_id = c.id
	AND p.sleeper_player_id = @player AND p.company = @company AND p.row_kind = @projection
ORDER BY c.target_week`

// LatestPlayerProjections returns one row for each week from firstWeek on that
// has a capture with rows from company, using that week's latest such capture.
func LatestPlayerProjections(db *gorm.DB, season string, firstWeek int, company, sleeperPlayerID string) ([]LatestPlayerProjection, error) {
	if company == "" {
		return nil, ErrProjectionCompanyRequired
	}
	var rows []LatestPlayerProjection
	err := db.Raw(latestPlayerProjectionsSQL, map[string]any{
		"season": season, "firstWeek": firstWeek, "company": company,
		"player": sleeperPlayerID, "projection": ProjectionRowKindProjection,
	}).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("latest player projections: %w", err)
	}
	return rows, nil
}
