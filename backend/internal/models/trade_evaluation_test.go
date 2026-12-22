package models_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"backend/internal/models"
)

func newTradeEvalTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.EspnRosterSnapshot{}, &models.SleeperProjectionCapture{},
		&models.SleeperPlayerProjection{}, &models.NFLKickoff{}, &models.NFLTeamBye{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	return db
}

func seedSnapshot(t *testing.T, db *gorm.DB, leagueID uint, season int, key string, at time.Time) {
	t.Helper()
	snap := models.EspnRosterSnapshot{
		LeagueID: leagueID, Season: season, CaptureKey: key, CapturedAt: at.UTC(), FinalScoringWeek: 17,
		SlotCounts:   json.RawMessage(`{"0":1,"20":5}`),
		ScoringItems: json.RawMessage(`[]`),
		Rosters:      json.RawMessage(`[{"team_id":3,"players":[{"espn_id":-16001,"lineup_slot_id":16,"eligible_slot_ids":[16,20]}]}]`),
	}
	if err := db.Create(&snap).Error; err != nil {
		t.Fatalf("create snapshot: %v", err)
	}
}

func TestLatestRosterSnapshot(t *testing.T) {
	db := newTradeEvalTestDB(t)
	base := time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC)
	seedSnapshot(t, db, 1, 2025, "old-season", base.Add(24*time.Hour))
	seedSnapshot(t, db, 1, 2026, "a", base)
	seedSnapshot(t, db, 1, 2026, "b", base.Add(time.Hour))
	seedSnapshot(t, db, 2, 2026, "other-league", base.Add(2*time.Hour))

	got, err := models.LatestRosterSnapshot(db, 1)
	if err != nil {
		t.Fatalf("LatestRosterSnapshot: %v", err)
	}
	if got == nil || got.Season != 2026 || got.CaptureKey != "b" {
		t.Fatalf("got %+v, want season 2026 capture b", got)
	}
	teams, err := got.DecodeRosters()
	if err != nil {
		t.Fatalf("DecodeRosters: %v", err)
	}
	if len(teams) != 1 || teams[0].TeamID != 3 || teams[0].Players[0].ESPNID != -16001 ||
		teams[0].Players[0].LineupSlotID != 16 || len(teams[0].Players[0].EligibleSlotIDs) != 2 {
		t.Errorf("rosters decoded as %+v", teams)
	}
	counts, err := got.DecodeSlotCounts()
	if err != nil {
		t.Fatalf("DecodeSlotCounts: %v", err)
	}
	if counts[0] != 1 || counts[20] != 5 || len(counts) != 2 {
		t.Errorf("slot counts decoded as %v", counts)
	}

	none, err := models.LatestRosterSnapshot(db, 9)
	if err != nil || none != nil {
		t.Errorf("league without snapshot: got %+v, %v; want nil, nil", none, err)
	}
}

func seedProjectionCapture(t *testing.T, db *gorm.DB, week int, at time.Time, company string, rows ...models.SleeperPlayerProjection) int64 {
	t.Helper()
	c := models.SleeperProjectionCapture{
		CaptureKey: fmt.Sprintf("%d:%d:%s", week, at.UnixNano(), company), Season: "2026", TargetWeek: week,
		CapturedAt: at.UTC(), Source: "sleeper", Trigger: models.ProjectionTriggerDailySweep,
		WeekPhase: models.WeekPhaseFuture, CompanyCounts: json.RawMessage(`{}`), MissingCompanies: json.RawMessage(`[]`),
	}
	if err := db.Create(&c).Error; err != nil {
		t.Fatalf("create capture: %v", err)
	}
	rows = append(rows, models.SleeperPlayerProjection{SleeperPlayerID: "filler", Company: company,
		RowKind: models.ProjectionRowKindProjection, Position: "QB"})
	for i := range rows {
		rows[i].CaptureID = c.ID
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("create rows: %v", err)
	}
	return c.ID
}

func pts(v float64) *float64 { return &v }

func TestLatestCapturesAndProjections(t *testing.T) {
	db := newTradeEvalTestDB(t)
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	full := models.SleeperPlayerProjection{SleeperPlayerID: "p1", Company: "rotowire", RowKind: models.ProjectionRowKindProjection,
		Position: "WR", PtsPPR: pts(18.5), PtsHalfPPR: pts(15.5), PtsStd: pts(12.5)}
	// Week 15: an older capture has p1, the newest one from rotowire does not.
	seedProjectionCapture(t, db, 15, base, "rotowire", full)
	newest15 := seedProjectionCapture(t, db, 15, base.Add(time.Hour), "rotowire")
	// A newer capture holding only another company is not rotowire's latest.
	seedProjectionCapture(t, db, 15, base.Add(2*time.Hour), "other", models.SleeperPlayerProjection{
		SleeperPlayerID: "p1", Company: "other", RowKind: models.ProjectionRowKindProjection, Position: "WR", PtsPPR: pts(30)})
	// Week 16: p1 with all three totals, and p2 as metadata only.
	w16 := seedProjectionCapture(t, db, 16, base, "rotowire", full, models.SleeperPlayerProjection{
		SleeperPlayerID: "p2", Company: "rotowire", RowKind: models.ProjectionRowKindMetadataOnly, Position: "RB"})
	// Week 17 has no capture at all; week 18 is outside the range.
	seedProjectionCapture(t, db, 18, base, "rotowire", full)

	caps, err := models.LatestCapturesByWeek(db, "2026", 15, 17, "rotowire")
	if err != nil {
		t.Fatalf("LatestCapturesByWeek: %v", err)
	}
	if len(caps) != 2 || caps[15].ID != newest15 || caps[16].ID != w16 {
		t.Fatalf("captures = %+v, want week 15 -> %d and week 16 -> %d only", caps, newest15, w16)
	}
	if !caps[15].CapturedAt.Equal(base.Add(time.Hour)) {
		t.Errorf("week 15 captured_at = %v", caps[15].CapturedAt)
	}

	got, err := models.ProjectionsForCaptures(db, []int64{newest15, w16}, "rotowire", []string{"p1", "p2"})
	if err != nil {
		t.Fatalf("ProjectionsForCaptures: %v", err)
	}
	if _, ok := got[newest15]["p1"]; ok {
		t.Error("week 15 fell back to an older capture's projection for p1")
	}
	p1 := got[w16]["p1"]
	if p1.PtsPPR == nil || *p1.PtsPPR != 18.5 || *p1.PtsHalfPPR != 15.5 || *p1.PtsStd != 12.5 {
		t.Errorf("week 16 p1 = %+v", p1)
	}
	if _, ok := got[w16]["p2"]; ok {
		t.Error("a metadata-only row must not count as a projection")
	}

	if _, err := models.LatestCapturesByWeek(db, "2026", 15, 17, ""); err != models.ErrProjectionCompanyRequired {
		t.Errorf("empty company: err = %v", err)
	}
}

// seedWeek stores a full slate for week: every team plays at kickoff except
// those listed in byes, which get a bye row, and those in missing, which get
// nothing.
func seedWeek(t *testing.T, db *gorm.DB, week int, kickoff time.Time, byes, missing []string) {
	t.Helper()
	skip := map[string]bool{}
	for _, team := range missing {
		skip[team] = true
	}
	isBye := map[string]bool{}
	for _, team := range byes {
		isBye[team] = true
	}
	for _, team := range models.NFLTeams {
		switch {
		case skip[team]:
		case isBye[team]:
			db.Create(&models.NFLTeamBye{Season: "2026", Week: week, Team: team, Source: "test"})
		default:
			db.Create(&models.NFLKickoff{Season: "2026", Week: week, Team: team, Opponent: "X",
				KickoffAt: kickoff.UTC(), Verified: true, Source: "test"})
		}
	}
}

func TestEvaluationHorizon(t *testing.T) {
	// Friday 2026-12-11, after week 15's Thursday game and before its Sunday games.
	now := time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC)
	thu15 := time.Date(2026, 12, 11, 1, 15, 0, 0, time.UTC)
	sun15 := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	thu16 := time.Date(2026, 12, 18, 1, 15, 0, 0, time.UTC)
	sun14 := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)

	cases := []struct {
		name  string
		seed  func(db *gorm.DB)
		final int
		want  models.Horizon
	}{
		{
			name: "week in progress moves on to the next week",
			seed: func(db *gorm.DB) {
				seedWeek(t, db, 14, sun14, nil, nil)
				seedWeek(t, db, 15, sun15, nil, []string{"KC", "LV"})
				db.Create(&models.NFLKickoff{Season: "2026", Week: 15, Team: "KC", Opponent: "LV", KickoffAt: thu15, Verified: true, Source: "test"})
				db.Create(&models.NFLKickoff{Season: "2026", Week: 15, Team: "LV", Opponent: "KC", KickoffAt: thu15, Verified: true, Source: "test"})
				seedWeek(t, db, 16, thu16, []string{"NE", "NYJ"}, nil)
			},
			final: 17,
			want:  models.Horizon{Status: models.HorizonOK, FirstWeek: 16, LastWeek: 17},
		},
		{
			name: "missing Thursday kickoff is not read as an untouched week",
			seed: func(db *gorm.DB) {
				seedWeek(t, db, 14, sun14, nil, nil)
				seedWeek(t, db, 15, sun15, nil, []string{"KC", "LV"})
				seedWeek(t, db, 16, thu16, nil, nil)
			},
			final: 17,
			want:  models.Horizon{Status: models.HorizonScheduleUnavailable, FirstWeek: 15, LastWeek: 17},
		},
		{
			name: "missing whole week",
			seed: func(db *gorm.DB) {
				seedWeek(t, db, 14, sun14, nil, nil)
				seedWeek(t, db, 16, thu16, nil, nil)
			},
			final: 17,
			want:  models.Horizon{Status: models.HorizonScheduleUnavailable, FirstWeek: 15, LastWeek: 17},
		},
		{
			name:  "empty schedule",
			seed:  func(db *gorm.DB) {},
			final: 17,
			want:  models.Horizon{Status: models.HorizonScheduleUnavailable, FirstWeek: 1, LastWeek: 17},
		},
		{
			name: "season over",
			seed: func(db *gorm.DB) {
				seedWeek(t, db, 14, sun14, nil, nil)
			},
			final: 14,
			want:  models.Horizon{Status: models.HorizonSeasonOver, FirstWeek: 15, LastWeek: 14},
		},
		{
			name: "next week complete with byes",
			seed: func(db *gorm.DB) {
				seedWeek(t, db, 14, sun14, nil, nil)
				seedWeek(t, db, 15, sun15.Add(48*time.Hour), []string{"DAL", "DEN"}, nil)
			},
			final: 17,
			want:  models.Horizon{Status: models.HorizonOK, FirstWeek: 15, LastWeek: 17},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newTradeEvalTestDB(t)
			tc.seed(db)
			got, err := models.EvaluationHorizon(db, "2026", tc.final, now)
			if err != nil {
				t.Fatalf("EvaluationHorizon: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
