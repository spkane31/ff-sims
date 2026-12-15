package models

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"gorm.io/gorm"
)

// EspnRosterSnapshot is one complete league roster capture, written by the
// ESPN worker. See migration 039 for the JSON layouts.
type EspnRosterSnapshot struct {
	LeagueID         uint            `gorm:"primaryKey;column:league_id"`
	Season           int             `gorm:"primaryKey;column:season"`
	CaptureKey       string          `gorm:"primaryKey;column:capture_key"`
	CapturedAt       time.Time       `gorm:"column:captured_at"`
	FinalScoringWeek int             `gorm:"column:final_scoring_week"`
	TradeDeadlineAt  *time.Time      `gorm:"column:trade_deadline_at"`
	SlotCounts       json.RawMessage `gorm:"column:slot_counts;type:jsonb"`
	ScoringItems     json.RawMessage `gorm:"column:scoring_items;type:jsonb"`
	Rosters          json.RawMessage `gorm:"column:rosters;type:jsonb"`
}

func (EspnRosterSnapshot) TableName() string { return "espn_roster_snapshots" }

// SnapshotTeam is one team's roster in a snapshot. TeamID is teams.id.
type SnapshotTeam struct {
	TeamID  uint             `json:"team_id"`
	Players []SnapshotPlayer `json:"players"`
}

// SnapshotPlayer is one roster member, identified by ESPN player ID (negative
// for team defenses). Join players.espn_id for the canonical player.
type SnapshotPlayer struct {
	ESPNID          int64 `json:"espn_id"`
	LineupSlotID    int   `json:"lineup_slot_id"`
	EligibleSlotIDs []int `json:"eligible_slot_ids"`
}

// DecodeRosters returns the snapshot's teams.
func (s EspnRosterSnapshot) DecodeRosters() ([]SnapshotTeam, error) {
	var teams []SnapshotTeam
	if err := json.Unmarshal(s.Rosters, &teams); err != nil {
		return nil, fmt.Errorf("decode snapshot rosters: %w", err)
	}
	return teams, nil
}

// DecodeSlotCounts returns the count of each ESPN lineup slot ID.
func (s EspnRosterSnapshot) DecodeSlotCounts() (map[int]int, error) {
	var raw map[string]int
	if err := json.Unmarshal(s.SlotCounts, &raw); err != nil {
		return nil, fmt.Errorf("decode snapshot slot counts: %w", err)
	}
	counts := make(map[int]int, len(raw))
	for k, v := range raw {
		id, err := strconv.Atoi(k)
		if err != nil {
			return nil, fmt.Errorf("decode snapshot slot counts: slot %q: %w", k, err)
		}
		counts[id] = v
	}
	return counts, nil
}

// LatestRosterSnapshot returns the league's newest snapshot from its latest
// season, or nil when the league has none.
func LatestRosterSnapshot(db *gorm.DB, leagueID uint) (*EspnRosterSnapshot, error) {
	var snap EspnRosterSnapshot
	res := db.Where("league_id = ?", leagueID).
		Order("season DESC, captured_at DESC, capture_key DESC").
		Limit(1).Find(&snap)
	if res.Error != nil {
		return nil, fmt.Errorf("latest roster snapshot: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}
	return &snap, nil
}

// WeekCapture is the capture a week's projections are read from.
type WeekCapture struct {
	ID         int64     `gorm:"column:id"`
	Week       int       `gorm:"column:week"`
	CapturedAt time.Time `gorm:"column:captured_at"`
}

// latestCapturesByWeekSQL picks each week's latest capture holding any of the
// company's rows, as latestPlayerProjectionsSQL does, so a projection the
// company later dropped never falls back to an older capture.
const latestCapturesByWeekSQL = `
SELECT c.id, c.target_week AS week, c.captured_at
FROM (
	SELECT DISTINCT target_week FROM sleeper_projection_captures
	WHERE season = @season AND target_week BETWEEN @first AND @last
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
)`

// LatestCapturesByWeek maps each week in [first, last] to its latest capture
// with rows from company. A week with no such capture is absent.
func LatestCapturesByWeek(db *gorm.DB, season string, first, last int, company string) (map[int]WeekCapture, error) {
	if company == "" {
		return nil, ErrProjectionCompanyRequired
	}
	var rows []WeekCapture
	if err := db.Raw(latestCapturesByWeekSQL, map[string]any{
		"season": season, "first": first, "last": last, "company": company,
	}).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("latest captures by week: %w", err)
	}
	out := make(map[int]WeekCapture, len(rows))
	for _, r := range rows {
		out[r.Week] = r
	}
	return out, nil
}

// PlayerPoints holds a player's three Sleeper totals from one capture. A nil
// total means the row has no value for that scoring.
type PlayerPoints struct {
	PtsPPR     *float64
	PtsHalfPPR *float64
	PtsStd     *float64
}

// ProjectionsForCaptures returns, per capture ID and Sleeper player ID, the
// company's projection rows. Metadata-only rows are not projections and are
// left out.
func ProjectionsForCaptures(db *gorm.DB, captureIDs []int64, company string, sleeperIDs []string) (map[int64]map[string]PlayerPoints, error) {
	if company == "" {
		return nil, ErrProjectionCompanyRequired
	}
	out := make(map[int64]map[string]PlayerPoints, len(captureIDs))
	if len(captureIDs) == 0 || len(sleeperIDs) == 0 {
		return out, nil
	}
	var rows []SleeperPlayerProjection
	if err := db.Select("capture_id", "sleeper_player_id", "pts_ppr", "pts_half_ppr", "pts_std").
		Where("capture_id IN ? AND company = ? AND row_kind = ? AND sleeper_player_id IN ?",
			captureIDs, company, ProjectionRowKindProjection, sleeperIDs).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("projections for captures: %w", err)
	}
	for _, r := range rows {
		if out[r.CaptureID] == nil {
			out[r.CaptureID] = map[string]PlayerPoints{}
		}
		out[r.CaptureID][r.SleeperPlayerID] = PlayerPoints{PtsPPR: r.PtsPPR, PtsHalfPPR: r.PtsHalfPPR, PtsStd: r.PtsStd}
	}
	return out, nil
}

// HorizonStatus says whether a league has weeks left to evaluate.
type HorizonStatus string

const (
	HorizonOK                  HorizonStatus = "ok"
	HorizonSeasonOver          HorizonStatus = "season_over"
	HorizonScheduleUnavailable HorizonStatus = "schedule_unavailable"
)

// Horizon is the range of weeks to evaluate. FirstWeek is the candidate week
// for every status, so a schedule_unavailable result names the week at fault.
type Horizon struct {
	Status    HorizonStatus
	FirstWeek int
	LastWeek  int
}

// EvaluationHorizon returns the weeks from the next full week through
// finalWeek. The candidate is the week after the latest one with any kickoff
// at or before now. Taking the first week whose earliest kickoff is in the
// future instead would treat a week as untouched when its Thursday row is
// missing. The candidate must account for every NFL team with a kickoff or a
// bye, otherwise the schedule is unavailable rather than the season over.
func EvaluationHorizon(db *gorm.DB, season string, finalWeek int, now time.Time) (Horizon, error) {
	var started int
	if err := db.Model(&NFLKickoff{}).Select("COALESCE(MAX(week), 0)").
		Where("season = ? AND kickoff_at <= ?", season, now.UTC()).
		Scan(&started).Error; err != nil {
		return Horizon{}, fmt.Errorf("latest started week: %w", err)
	}
	h := Horizon{FirstWeek: started + 1, LastWeek: finalWeek}
	if h.FirstWeek > finalWeek {
		h.Status = HorizonSeasonOver
		return h, nil
	}

	var teams []string
	if err := db.Raw(`SELECT team FROM nfl_kickoffs WHERE season = ? AND week = ?
		UNION SELECT team FROM nfl_team_byes WHERE season = ? AND week = ?`,
		season, h.FirstWeek, season, h.FirstWeek).Scan(&teams).Error; err != nil {
		return Horizon{}, fmt.Errorf("teams scheduled in week %d: %w", h.FirstWeek, err)
	}
	present := make(map[string]bool, len(teams))
	for _, team := range teams {
		present[team] = true
	}
	for _, team := range NFLTeams {
		if !present[team] {
			h.Status = HorizonScheduleUnavailable
			return h, nil
		}
	}
	h.Status = HorizonOK
	return h, nil
}
