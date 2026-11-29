// Package playerstatus stores timestamped snapshots of Sleeper player
// availability (NFL team, roster status, injury designation) so replay can ask
// what was known about a player at a given time.
//
// Sleeper reports a player's current injury tag, not a designation for a
// specific game, so observations default to unknown applicability. A current
// Out or IR observation can therefore coexist with a positive forecast for a
// later week.
package playerstatus

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"backend/internal/models"
	"backend/internal/sleeper"
)

// Sources identify which Sleeper response a capture was taken from.
const (
	SourcePlayersBulk = "sleeper_players_bulk"
	SourceProjections = "sleeper_projections"
)

// Applicability values stored with each observation.
const (
	ApplicabilityUnknown = "unknown"
	ApplicabilityGame    = "game"
	ApplicabilityWeek    = "week"
)

// FantasyPositions limits snapshots to the positions captured for projections.
var FantasyPositions = map[string]bool{
	"QB": true, "RB": true, "WR": true, "TE": true, "K": true, "DEF": true,
}

// IsFantasyEligible reports whether a player's primary position or any of
// their Sleeper fantasy_positions is in FantasyPositions. Primary position
// alone misses two-way players and fullbacks. Projection and status captures
// share this rule so they cover the same players.
func IsFantasyEligible(position string, fantasyPositions []string) bool {
	if FantasyPositions[position] {
		return true
	}
	for _, p := range fantasyPositions {
		if FantasyPositions[p] {
			return true
		}
	}
	return false
}

// maxReportedIDs caps player ID lists carried in reports so a bad response
// cannot bloat Temporal workflow results.
const maxReportedIDs = 50

// ErrCaptureConflict is returned when a capture ID already exists with
// different contents. Captures are immutable, so nothing is written.
var ErrCaptureConflict = errors.New("capture already exists with different contents")

// Capture identifies one fetch. ID is shared with the projection batch when
// the observations come from a projection response.
type Capture struct {
	ID         string
	Source     string
	Season     string // empty when unknown
	Week       int    // 0 when unknown
	ObservedAt time.Time
}

// Applicability ties a designation to a game or target week. Set it only when
// verified evidence supports it; the zero value records unknown.
type Applicability struct {
	GameID string
	Week   int
}

// Observation is one player's availability as reported in a capture.
type Observation struct {
	SleeperPlayerID string
	NflTeam         *string
	RosterStatus    *string
	InjuryStatus    *string
	InjuryStartDate *string
	NewsUpdatedMs   *int64
	Applicability   Applicability
}

// Report summarizes one status write for Temporal workflow results and logs.
type Report struct {
	CaptureID            string
	Source               string
	ObservedAt           time.Time
	Observations         int
	ApplicabilityUnknown int

	// MissingMetadata counts projection rows without a nested player object,
	// so their status was not observed. MissingMetadataPlayerIDs holds up to
	// maxReportedIDs of them.
	MissingMetadata          int
	MissingMetadataPlayerIDs []string

	// ConflictingDuplicates counts players that appeared more than once in the
	// response with different status values. The first row wins.
	ConflictingDuplicates int

	// PreviousCaptureAt is the latest earlier capture from the same source
	// that holds any observations, or nil if none exists. Stale is true when it is older than the expected
	// cadence, meaning coverage between the two captures is missing.
	PreviousCaptureAt *time.Time
	Stale             bool

	// Warnings lists non-fatal gaps such as an unknown observed week.
	Warnings []string

	// WriteError is set when the status write failed. Callers report it rather
	// than failing, since retrying would refetch Sleeper's bulk feed.
	WriteError string
}

// FromBulkPlayers converts the bulk /v1/players/nfl response into
// observations for fantasy-position players who are active, on a team, or
// carry an injury designation. Retired players without any of those are
// skipped to keep daily snapshots small, unless they are in tracked: a player
// observed before needs a new row on leaving coverage, or AsOf would keep
// returning their old team and tag.
func FromBulkPlayers(players map[string]sleeper.Player, tracked map[string]bool) []Observation {
	obs := make([]Observation, 0, len(players)/4)
	for id, p := range players {
		active := p.Active != nil && *p.Active
		covered := IsFantasyEligible(p.Position, p.FantasyPositions) && (active || p.Team != "" || p.InjuryStatus != nil)
		if !covered && !tracked[id] {
			continue
		}
		o := fromAvailability(id, p.PlayerAvailability)
		if p.Team != "" {
			team := p.Team
			o.NflTeam = &team
		}
		obs = append(obs, o)
	}
	return obs
}

// FromProjectionRows converts the nested player objects of a projection
// response into observations, including metadata-only rows. Players with no
// nested object on any company's row are returned as missing coverage. Rows
// outside fantasy positions are skipped.
func FromProjectionRows(rows []sleeper.Projection) (obs []Observation, missing []string) {
	hasPlayer := make(map[string]bool, len(rows))
	for _, r := range rows {
		if r.Player != nil {
			hasPlayer[r.PlayerID] = true
		}
	}
	reported := map[string]bool{}
	for _, r := range rows {
		if r.PlayerID == "" {
			continue
		}
		if r.Player == nil {
			if !hasPlayer[r.PlayerID] && !reported[r.PlayerID] {
				reported[r.PlayerID] = true
				missing = append(missing, r.PlayerID)
			}
			continue
		}
		if r.Player.Position != "" && !IsFantasyEligible(r.Player.Position, r.Player.FantasyPositions) {
			continue
		}
		o := fromAvailability(r.PlayerID, r.Player.PlayerAvailability)
		o.NflTeam = optString(string(r.Player.Team))
		obs = append(obs, o)
	}
	return obs, missing
}

func fromAvailability(id string, a sleeper.PlayerAvailability) Observation {
	o := Observation{
		SleeperPlayerID: id,
		RosterStatus:    nonEmpty(a.Status),
		InjuryStatus:    nonEmpty(a.InjuryStatus),
		InjuryStartDate: nonEmpty(a.InjuryStartDate),
	}
	if a.NewsUpdated != nil && a.NewsUpdated.Valid {
		v := a.NewsUpdated.Value
		o.NewsUpdatedMs = &v
	}
	return o
}

func nonEmpty(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	v := *s
	return &v
}

// Write stores the capture and its observations in one transaction. Pass the
// projection writer's transaction as db to publish both streams atomically.
// Captures are immutable: repeating an identical write is a no-op, and reusing
// an ID with different contents returns ErrCaptureConflict. missing lists projection rows without player metadata.
// staleAfter is the expected gap between captures from this source.
func Write(ctx context.Context, db *gorm.DB, c Capture, obs []Observation, missing []string, staleAfter time.Duration) (Report, error) {
	// PostgreSQL keeps microseconds. Truncating first keeps the reported time
	// equal to the stored one, for AsOf and for comparing retries.
	c.ObservedAt = c.ObservedAt.UTC().Truncate(time.Microsecond)
	observedAt := c.ObservedAt
	r := Report{
		CaptureID:       c.ID,
		Source:          c.Source,
		ObservedAt:      c.ObservedAt,
		MissingMetadata: len(missing),
	}
	if len(missing) > 0 {
		r.MissingMetadataPlayerIDs = capIDs(missing)
	}
	if c.ID == "" || c.Source == "" || c.ObservedAt.IsZero() {
		return r, errors.New("playerstatus: capture ID, source and observed time are required")
	}

	rows, conflicts, err := toRows(c, observedAt, obs)
	if err != nil {
		return r, err
	}
	r.ConflictingDuplicates = conflicts
	for _, row := range rows {
		if row.Applicability == ApplicabilityUnknown {
			r.ApplicabilityUnknown++
		}
	}

	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var prev models.SleeperStatusCapture
		res := tx.Where("source = ? AND observed_at < ? AND observation_count > 0", c.Source, observedAt).
			Order("observed_at DESC").Limit(1).Find(&prev)
		if res.Error != nil {
			return fmt.Errorf("find previous %s capture: %w", c.Source, res.Error)
		}
		if res.RowsAffected > 0 {
			at := prev.ObservedAt.UTC()
			r.PreviousCaptureAt = &at
			r.Stale = staleAfter > 0 && observedAt.Sub(at) > staleAfter
		}

		capture := models.SleeperStatusCapture{
			CaptureID:        c.ID,
			Source:           c.Source,
			ObservedSeason:   optString(c.Season),
			ObservedWeek:     optInt(c.Week),
			ObservedAt:       observedAt,
			ObservationCount: len(rows),
		}
		ins := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&capture)
		if ins.Error != nil {
			return fmt.Errorf("insert capture %s: %w", c.ID, ins.Error)
		}
		if ins.RowsAffected == 0 {
			return verifyExisting(tx, capture, rows)
		}
		if len(rows) == 0 {
			return nil
		}
		if err := tx.CreateInBatches(rows, 500).Error; err != nil {
			return fmt.Errorf("insert %d observations for capture %s: %w", len(rows), c.ID, err)
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	r.Observations = len(rows)
	return r, nil
}

// verifyExisting returns ErrCaptureConflict unless the stored capture matches
// want and rows exactly.
func verifyExisting(tx *gorm.DB, want models.SleeperStatusCapture, rows []models.SleeperPlayerStatusObservation) error {
	var got models.SleeperStatusCapture
	if err := tx.Where("capture_id = ?", want.CaptureID).First(&got).Error; err != nil {
		return fmt.Errorf("load existing capture %s: %w", want.CaptureID, err)
	}
	var stored []models.SleeperPlayerStatusObservation
	if err := tx.Where("capture_id = ?", want.CaptureID).Find(&stored).Error; err != nil {
		return fmt.Errorf("load existing observations for capture %s: %w", want.CaptureID, err)
	}
	conflict := fmt.Errorf("capture %s: %w", want.CaptureID, ErrCaptureConflict)
	if got.Source != want.Source || !equal(got.ObservedSeason, want.ObservedSeason) ||
		!equal(got.ObservedWeek, want.ObservedWeek) || !got.ObservedAt.Equal(want.ObservedAt) ||
		got.ObservationCount != want.ObservationCount || len(stored) != len(rows) {
		return conflict
	}
	byID := make(map[string]models.SleeperPlayerStatusObservation, len(stored))
	for _, row := range stored {
		byID[row.SleeperPlayerID] = row
	}
	for _, row := range rows {
		old, ok := byID[row.SleeperPlayerID]
		if !ok || !sameStatus(old, row) || old.Applicability != row.Applicability ||
			!equal(old.ApplicableGameID, row.ApplicableGameID) || !equal(old.ApplicableWeek, row.ApplicableWeek) {
			return conflict
		}
	}
	return nil
}

func toRows(c Capture, observedAt time.Time, obs []Observation) ([]models.SleeperPlayerStatusObservation, int, error) {
	byID := make(map[string]int, len(obs))
	rows := make([]models.SleeperPlayerStatusObservation, 0, len(obs))
	conflicts := 0
	for _, o := range obs {
		if o.SleeperPlayerID == "" {
			continue
		}
		row := models.SleeperPlayerStatusObservation{
			CaptureID:       c.ID,
			SleeperPlayerID: o.SleeperPlayerID,
			Source:          c.Source,
			ObservedSeason:  optString(c.Season),
			ObservedWeek:    optInt(c.Week),
			ObservedAt:      observedAt,
			NflTeam:         o.NflTeam,
			RosterStatus:    o.RosterStatus,
			InjuryStatus:    o.InjuryStatus,
			InjuryStartDate: o.InjuryStartDate,
			NewsUpdatedMs:   o.NewsUpdatedMs,
			Applicability:   ApplicabilityUnknown,
		}
		switch {
		case o.Applicability.GameID != "" && o.Applicability.Week != 0:
			return nil, 0, fmt.Errorf("playerstatus: player %s has both game and week applicability", o.SleeperPlayerID)
		case o.Applicability.GameID != "":
			row.Applicability = ApplicabilityGame
			row.ApplicableGameID = optString(o.Applicability.GameID)
		case o.Applicability.Week != 0:
			row.Applicability = ApplicabilityWeek
			row.ApplicableWeek = optInt(o.Applicability.Week)
		}
		if i, ok := byID[o.SleeperPlayerID]; ok {
			if !sameStatus(rows[i], row) {
				conflicts++
			}
			continue
		}
		byID[o.SleeperPlayerID] = len(rows)
		rows = append(rows, row)
	}
	return rows, conflicts, nil
}

func sameStatus(a, b models.SleeperPlayerStatusObservation) bool {
	return equal(a.NflTeam, b.NflTeam) && equal(a.RosterStatus, b.RosterStatus) &&
		equal(a.InjuryStatus, b.InjuryStatus) && equal(a.InjuryStartDate, b.InjuryStartDate) &&
		equal(a.NewsUpdatedMs, b.NewsUpdatedMs)
}

func equal[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func optInt(v int) *int {
	if v == 0 {
		return nil
	}
	return &v
}

func capIDs(ids []string) []string {
	out := append([]string(nil), ids...)
	sort.Strings(out)
	if len(out) > maxReportedIDs {
		out = out[:maxReportedIDs]
	}
	return out
}

// TrackedPlayers returns every player with a stored observation from any
// source, for FromBulkPlayers.
func TrackedPlayers(ctx context.Context, db *gorm.DB) (map[string]bool, error) {
	var ids []string
	if err := db.WithContext(ctx).Model(&models.SleeperPlayerStatusObservation{}).
		Distinct().Pluck("sleeper_player_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("load tracked players: %w", err)
	}
	tracked := make(map[string]bool, len(ids))
	for _, id := range ids {
		tracked[id] = true
	}
	return tracked, nil
}

// LatestCapture returns source's newest capture observed at or after since, or
// nil if there is none.
func LatestCapture(ctx context.Context, db *gorm.DB, source string, since time.Time) (*models.SleeperStatusCapture, error) {
	var captures []models.SleeperStatusCapture
	if err := db.WithContext(ctx).Where("source = ? AND observed_at >= ?", source, since.UTC()).
		Order("observed_at DESC").Limit(1).Find(&captures).Error; err != nil {
		return nil, fmt.Errorf("load latest %s capture: %w", source, err)
	}
	if len(captures) == 0 {
		return nil, nil
	}
	return &captures[0], nil
}

// AsOf returns the latest observation at or before asOf for each requested
// player. source restricts the lookup to one capture source; empty means any.
// Players never observed by asOf are absent from the result.
func AsOf(ctx context.Context, db *gorm.DB, asOf time.Time, source string, playerIDs []string) (map[string]models.SleeperPlayerStatusObservation, error) {
	out := make(map[string]models.SleeperPlayerStatusObservation, len(playerIDs))
	if len(playerIDs) == 0 {
		return out, nil
	}
	asOf = asOf.UTC()

	latest := db.Model(&models.SleeperPlayerStatusObservation{}).
		Select("sleeper_player_id, MAX(observed_at) AS observed_at").
		Where("sleeper_player_id IN ? AND observed_at <= ?", playerIDs, asOf).
		Group("sleeper_player_id")
	if source != "" {
		latest = latest.Where("source = ?", source)
	}

	q := db.WithContext(ctx).Table("sleeper_player_status_observations AS o").
		Select("o.*").
		Joins("JOIN (?) AS l ON l.sleeper_player_id = o.sleeper_player_id AND l.observed_at = o.observed_at", latest).
		Order("o.source")
	if source != "" {
		q = q.Where("o.source = ?", source)
	}

	var rows []models.SleeperPlayerStatusObservation
	if err := q.Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("player status as of %s: %w", asOf.Format(time.RFC3339), err)
	}
	for _, row := range rows {
		if _, seen := out[row.SleeperPlayerID]; !seen {
			out[row.SleeperPlayerID] = row
		}
	}
	return out, nil
}
