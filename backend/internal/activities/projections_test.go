package activities_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"backend/internal/activities"
	"backend/internal/dbmigrate"
	"backend/internal/kickoffs"
	"backend/internal/models"
	"backend/internal/playerstatus"
	"backend/internal/sleeper"
	"backend/internal/testutil"
	"backend/migrations"
)

func newProjectionTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := newTestDB(t)
	if err := db.AutoMigrate(
		&models.NFLKickoff{},
		&models.NFLTeamBye{},
		&models.SleeperProjectionCapture{},
		&models.SleeperProjectionCaptureGame{},
		&models.SleeperPlayerProjection{},
		&models.SleeperPlayerStatusObservation{},
	); err != nil {
		t.Fatalf("automigrate projections: %v", err)
	}
	return db
}

type projRow map[string]any

var slateOpponents = map[string]string{
	"GB": "DET", "DET": "GB", "DAL": "SEA", "SEA": "DAL",
	"KC": "DEN", "DEN": "KC", "NYG": "PHI", "PHI": "NYG",
}

func projectionRow(player, company, position, team, gameID string, stats map[string]any) projRow {
	r := projRow{
		"player_id": player, "company": company, "category": "proj",
		"season": "2026", "season_type": "regular", "week": 13,
		"stats": stats,
		"player": map[string]any{
			"position": position, "team": team, "injury_status": nil,
			"injury_start_date": nil, "news_updated": nil,
		},
	}
	if team != "" {
		r["team"] = team
		// Sleeper leaves opponent null on metadata-only rows.
		if _, metadataOnly := stats["adp_dd_ppr"]; !metadataOnly {
			r["opponent"] = slateOpponents[team]
		}
	}
	if gameID != "" {
		r["game_id"] = gameID
		r["last_modified"] = int64(1795887636945)
	}
	return r
}

// projectionServer serves rows for every projections request and records the
// last query string.
func projectionServer(t *testing.T, rows []projRow, lastQuery *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/projections/nfl/2026/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if lastQuery != nil {
			*lastQuery = r.URL.RawQuery
		}
		json.NewEncoder(w).Encode(rows)
	}))
	t.Cleanup(srv.Close)
	return srv
}

var (
	thu     = time.Date(2026, 12, 4, 1, 15, 0, 0, time.UTC)  // Thu 20:15 ET
	sunEarl = time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)  // Sun 13:00 ET
	sunLate = time.Date(2026, 12, 6, 21, 25, 0, 0, time.UTC) // Sun 16:25 ET
	mon     = time.Date(2026, 12, 8, 1, 15, 0, 0, time.UTC)  // Mon 20:15 ET
)

// seedSplitSlate schedules a complete week: Thursday, Sunday early, Sunday
// late and Monday games, with every other team on bye.
func seedSplitSlate(t *testing.T, db *gorm.DB, verified bool) {
	t.Helper()
	playing := map[string]bool{}
	defer func() {
		for _, team := range models.NFLTeams {
			if !playing[team] {
				if err := db.Create(&models.NFLTeamBye{Season: "2026", Week: 13, Team: team, Source: "test"}).Error; err != nil {
					t.Fatalf("seed bye: %v", err)
				}
			}
		}
	}()
	for _, g := range []struct {
		away, home string
		at         time.Time
	}{
		{"GB", "DET", thu},
		{"DAL", "SEA", sunEarl},
		{"KC", "DEN", sunLate},
		{"NYG", "PHI", mon},
	} {
		playing[g.away], playing[g.home] = true, true
		for _, k := range []models.NFLKickoff{
			{Season: "2026", Week: 13, Team: g.away, Opponent: g.home, KickoffAt: g.at, Verified: verified, Source: "test"},
			{Season: "2026", Week: 13, Team: g.home, Opponent: g.away, KickoffAt: g.at, Verified: verified, Source: "test"},
		} {
			if err := db.Create(&k).Error; err != nil {
				t.Fatalf("seed kickoff: %v", err)
			}
		}
	}
}

func slateRows() []projRow {
	return []projRow{
		projectionRow("gb1", "rotowire", "QB", "GB", "g-thu", map[string]any{"pts_ppr": 20.5, "pass_yd": 250.0}),
		projectionRow("det1", "rotowire", "RB", "DET", "g-thu", map[string]any{"pts_ppr": 11.0, "rush_yd": 70.0}),
		projectionRow("sea1", "rotowire", "WR", "SEA", "g-early", map[string]any{"pts_ppr": 28.43, "pts_half_ppr": 24.58, "pts_std": 20.72, "rec": 7.7}),
		projectionRow("sea1", "numberfire", "WR", "SEA", "g-early", map[string]any{"pts_ppr": 25.0, "rec": 7.0}),
		projectionRow("dal1", "rotowire", "K", "DAL", "g-early", map[string]any{"pts_ppr": 0.0, "pts_std": 0.0, "fgm": 0.0}),
		projectionRow("DEN", "rotowire", "DEF", "DEN", "g-late", map[string]any{"pts_ppr": 12.63, "sack": 3.07}),
		projectionRow("kc1", "rotowire", "TE", "KC", "g-late", map[string]any{"pts_ppr": 9.0, "rec": 5.0}),
		projectionRow("phi1", "rotowire", "RB", "PHI", "g-mon", map[string]any{"pts_ppr": 17.0, "rush_yd": 90.0}),
		projectionRow("nyg1", "rotowire", "WR", "NYG", "g-mon", map[string]any{"pts_ppr": 8.0, "rec": 4.0}),
		// Free agent with only draft-ranking metadata.
		projectionRow("fa1", "rotowire", "WR", "", "", map[string]any{"adp_dd_ppr": 1000.0}),
		// IDP row: filtered out.
		projectionRow("lb1", "rotowire", "LB", "SEA", "g-early", map[string]any{"idp_tkl": 6.0}),
	}
}

func newProjectionActivities(db *gorm.DB, srv *httptest.Server, now time.Time) *activities.ProjectionActivities {
	return &activities.ProjectionActivities{
		DB:        db,
		Sleeper:   sleeper.NewWithBaseURL(srv.URL),
		Companies: []string{"rotowire", "numberfire", "fantasypros"},
		Now:       func() time.Time { return now },
	}
}

func captureParams(key string, week, current int) activities.CaptureProjectionsParams {
	return activities.CaptureProjectionsParams{CaptureKey: key, Season: "2026", Week: week, CurrentWeek: current, Trigger: models.ProjectionTriggerDailySweep}
}

func TestCaptureProjections_PregamePreservesRowKindsAndStatuses(t *testing.T) {
	db := newProjectionTestDB(t)
	seedSplitSlate(t, db, true)
	var query string
	srv := projectionServer(t, slateRows(), &query)
	capturedAt := thu.Add(-3 * time.Hour)
	pa := newProjectionActivities(db, srv, capturedAt)

	res, err := pa.CaptureProjections(context.Background(), captureParams("run-1:13", 13, 13))
	if err != nil {
		t.Fatalf("CaptureProjections: %v", err)
	}
	if !strings.Contains(query, "position%5B%5D=QB") || !strings.Contains(query, "season_type=regular") {
		t.Errorf("unexpected query %q", query)
	}
	if res.Skipped || res.WeekPhase != models.WeekPhasePregame || res.ReplayEligible == nil || !*res.ReplayEligible {
		t.Fatalf("expected replay-eligible pregame capture, got %+v", res)
	}
	if res.Rows != 10 || res.MetadataOnlyRows != 1 || res.SourceRows != 11 {
		t.Errorf("rows=%d metadata=%d source=%d, want 10/1/11", res.Rows, res.MetadataOnlyRows, res.SourceRows)
	}
	if res.CompanyCounts["rotowire"] != 9 || res.CompanyCounts["numberfire"] != 1 {
		t.Errorf("company counts %v", res.CompanyCounts)
	}
	if len(res.MissingCompanies) != 1 || res.MissingCompanies[0] != "fantasypros" {
		t.Errorf("missing companies %v, want [fantasypros]", res.MissingCompanies)
	}

	var capture models.SleeperProjectionCapture
	db.First(&capture)
	if !capture.CapturedAt.Equal(capturedAt) || capture.Source != "sleeper" || capture.TargetWeek != 13 {
		t.Errorf("capture %+v", capture)
	}

	get := func(player, company string) *models.SleeperPlayerProjection {
		var p models.SleeperPlayerProjection
		if err := db.Where("sleeper_player_id = ? AND company = ?", player, company).First(&p).Error; err != nil {
			return nil
		}
		return &p
	}
	if k := get("dal1", "rotowire"); k == nil || k.PtsPPR == nil || *k.PtsPPR != 0 || k.PtsHalfPPR != nil || k.RowKind != models.ProjectionRowKindProjection {
		t.Errorf("explicit zero not preserved: %+v", k)
	}
	if fa := get("fa1", "rotowire"); fa == nil || fa.RowKind != models.ProjectionRowKindMetadataOnly || fa.PtsPPR != nil {
		t.Errorf("metadata-only row not preserved: %+v", fa)
	}
	if lb := get("lb1", "rotowire"); lb != nil {
		t.Errorf("IDP row stored: %+v", lb)
	}
	if nf := get("sea1", "numberfire"); nf == nil || *nf.PtsPPR != 25 {
		t.Errorf("second company row: %+v", nf)
	}
	if rw := get("sea1", "rotowire"); rw == nil || rw.ProviderLastModified == nil || rw.ProviderLastModified.UnixMilli() != 1795887636945 {
		t.Errorf("provider last_modified: %+v", rw)
	}

	var obs []models.SleeperPlayerStatusObservation
	db.Order("sleeper_player_id").Find(&obs)
	if len(obs) != 9 || res.StatusObservations != 9 {
		t.Fatalf("expected one status observation per player (9), got %d", len(obs))
	}
	for _, o := range obs {
		if o.CaptureID != capture.CaptureKey || !o.ObservedAt.Equal(capturedAt) {
			t.Errorf("observation not tied to capture: %+v", o)
		}
		if o.InjuryStatus != nil || o.Source != playerstatus.SourceProjections {
			t.Errorf("null status or source not preserved: %+v", o)
		}
	}

	var games []models.SleeperProjectionCaptureGame
	db.Find(&games)
	if len(games) != 4 {
		t.Fatalf("expected 4 games, got %d", len(games))
	}
	for _, g := range games {
		if !g.KickoffVerified || g.ReplayEligible == nil || !*g.ReplayEligible || g.KickoffAt == nil {
			t.Errorf("game %+v should be verified and replay-eligible", g)
		}
	}
}

// Sleeper's position[] filter matches fantasy_positions, so it returns players
// such as Travis Hunter (DB, eligible at WR) and fullbacks (eligible at RB).
// Both their projections and their status must be kept.
func TestCaptureProjections_KeepsPlayersEligibleByFantasyPositions(t *testing.T) {
	db := newProjectionTestDB(t)
	seedSplitSlate(t, db, true)
	withEligibility := func(r projRow, positions ...string) projRow {
		r["player"].(map[string]any)["fantasy_positions"] = positions
		return r
	}
	rows := append(slateRows(),
		withEligibility(projectionRow("hunter", "rotowire", "DB", "SEA", "g-early", map[string]any{"pts_ppr": 3.36, "rec": 1.0}), "DB", "WR"),
		withEligibility(projectionRow("fullback", "rotowire", "FB", "DAL", "g-early", map[string]any{"pts_ppr": 0.83, "rush_yd": 2.0}), "RB"),
		withEligibility(projectionRow("corner", "rotowire", "CB", "SEA", "g-early", map[string]any{"idp_tkl": 4.0}), "DB"),
	)
	pa := newProjectionActivities(db, projectionServer(t, rows, nil), thu.Add(-3*time.Hour))

	res, err := pa.CaptureProjections(context.Background(), captureParams("run-1:13", 13, 13))
	if err != nil {
		t.Fatalf("CaptureProjections: %v", err)
	}
	if res.Rows != 12 || res.StatusObservations != 11 {
		t.Errorf("rows=%d status=%d, want 12/11", res.Rows, res.StatusObservations)
	}
	for id, want := range map[string]struct {
		position string
		pts      float64
	}{"hunter": {"DB", 3.36}, "fullback": {"FB", 0.83}} {
		var p models.SleeperPlayerProjection
		if err := db.Where("sleeper_player_id = ?", id).First(&p).Error; err != nil {
			t.Errorf("%s projection not stored: %v", id, err)
			continue
		}
		if p.Position != want.position || p.PtsPPR == nil || *p.PtsPPR != want.pts {
			t.Errorf("%s projection %+v, want position %s and %v points", id, p, want.position, want.pts)
		}
		var o models.SleeperPlayerStatusObservation
		if err := db.Where("sleeper_player_id = ?", id).First(&o).Error; err != nil {
			t.Errorf("%s status not stored: %v", id, err)
		}
	}
	var corners int64
	db.Model(&models.SleeperPlayerProjection{}).Where("sleeper_player_id = ?", "corner").Count(&corners)
	if corners != 0 {
		t.Error("player with no fantasy eligibility was stored")
	}
}

func TestCaptureProjections_SkipsWeekAfterPostMNFRewrite(t *testing.T) {
	db := newProjectionTestDB(t)
	seedSplitSlate(t, db, true)
	// Tuesday morning: Sleeper still reports week 13 and has rewritten
	// projections after Monday Night Football.
	rows := slateRows()
	rows[7]["stats"] = map[string]any{"pts_ppr": 31.0, "rush_yd": 160.0}
	srv := projectionServer(t, rows, nil)
	pa := newProjectionActivities(db, srv, mon.Add(10*time.Hour))

	res, err := pa.CaptureProjections(context.Background(), captureParams("run-1:13", 13, 13))
	if err != nil {
		t.Fatalf("CaptureProjections: %v", err)
	}
	if !res.Skipped || !strings.Contains(res.SkipReason, "final verified kickoff") {
		t.Fatalf("expected skip after final kickoff, got %+v", res)
	}
	var n int64
	db.Model(&models.SleeperProjectionCapture{}).Count(&n)
	if n != 0 {
		t.Errorf("expected no capture written, got %d", n)
	}
}

func TestCaptureProjections_SplitSundaySlateLimitsReplayToLaterGames(t *testing.T) {
	db := newProjectionTestDB(t)
	seedSplitSlate(t, db, true)
	srv := projectionServer(t, slateRows(), nil)
	// Between the Sunday early and late windows.
	capturedAt := sunEarl.Add(90 * time.Minute)
	pa := newProjectionActivities(db, srv, capturedAt)

	res, err := pa.CaptureProjections(context.Background(), captureParams("run-1:13", 13, 13))
	if err != nil {
		t.Fatalf("CaptureProjections: %v", err)
	}
	if res.WeekPhase != models.WeekPhaseInProgress || res.ReplayEligible == nil || !*res.ReplayEligible {
		t.Fatalf("expected in-progress capture, got %+v", res)
	}
	eligible := map[string]bool{}
	var games []models.SleeperProjectionCaptureGame
	db.Find(&games)
	for _, g := range games {
		eligible[g.GameID] = g.ReplayEligible != nil && *g.ReplayEligible
	}
	want := map[string]bool{"g-thu": false, "g-early": false, "g-late": true, "g-mon": true}
	for id, w := range want {
		if eligible[id] != w {
			t.Errorf("game %s eligible=%v, want %v", id, eligible[id], w)
		}
	}

	got, err := models.ReplayProjections(db, "2026", 13, "rotowire", sunLate)
	if err != nil {
		t.Fatalf("ReplayProjections: %v", err)
	}
	var ids []string
	for _, p := range got {
		ids = append(ids, p.SleeperPlayerID)
	}
	if strings.Join(ids, ",") != "DEN,kc1,nyg1,phi1" {
		t.Errorf("replay rows %v, want only late Sunday and Monday players", ids)
	}
	if _, err := models.ReplayProjections(db, "2026", 13, "", sunLate); err != models.ErrProjectionCompanyRequired {
		t.Errorf("expected company to be required, got %v", err)
	}
}

func TestCaptureProjections_DelayedCaptureMissesThursdayWindow(t *testing.T) {
	db := newProjectionTestDB(t)
	seedSplitSlate(t, db, true)
	srv := projectionServer(t, slateRows(), nil)
	// The Thursday pregame run was delayed past kickoff.
	capturedAt := thu.Add(30 * time.Minute)
	pa := newProjectionActivities(db, srv, capturedAt)
	params := captureParams("pregame-thu", 13, 13)
	params.Trigger = models.ProjectionTriggerPregame
	params.WindowKickoff = &thu

	if _, err := pa.CaptureProjections(context.Background(), params); err != nil {
		t.Fatalf("CaptureProjections: %v", err)
	}
	var g models.SleeperProjectionCaptureGame
	db.Where("game_id = ?", "g-thu").First(&g)
	if g.ReplayEligible == nil || *g.ReplayEligible {
		t.Errorf("Thursday game must not be replay-eligible from a post-kickoff capture: %+v", g)
	}
	if g.KickoffAt == nil || !g.KickoffAt.Equal(thu) {
		t.Errorf("game cutoff not recorded: %+v", g)
	}

	pa.Now = func() time.Time { return capturedAt.Add(time.Hour) }
	health, err := pa.ReportProjectionHealth(context.Background(), activities.ProjectionHealthParams{Season: "2026", Weeks: []int{13}})
	if err != nil {
		t.Fatalf("ReportProjectionHealth: %v", err)
	}
	if len(health.MissedWindows) != 1 || !health.MissedWindows[0].KickoffAt.Equal(thu) {
		t.Errorf("expected the Thursday window reported missed, got %+v", health.MissedWindows)
	}
	if health.LastCaptureAge != time.Hour {
		t.Errorf("last capture age %s, want 1h", health.LastCaptureAge)
	}
}

func TestCaptureProjections_WithoutVerifiedSchedule(t *testing.T) {
	db := newProjectionTestDB(t)
	seedSplitSlate(t, db, false) // provisional only
	srv := projectionServer(t, slateRows(), nil)
	pa := newProjectionActivities(db, srv, thu.Add(-72*time.Hour))

	future, err := pa.CaptureProjections(context.Background(), captureParams("run-1:13", 13, 12))
	if err != nil {
		t.Fatalf("future capture: %v", err)
	}
	if future.WeekPhase != models.WeekPhaseFuture || future.ReplayEligible != nil || future.StatusObservations != 0 {
		t.Errorf("future week should leave eligibility unset and skip statuses: %+v", future)
	}

	current, err := pa.CaptureProjections(context.Background(), captureParams("run-2:13", 13, 13))
	if err != nil {
		t.Fatalf("current capture: %v", err)
	}
	if current.WeekPhase != models.WeekPhaseUnverified || current.ReplayEligible == nil || *current.ReplayEligible {
		t.Errorf("current week without verified kickoffs must not be replay-eligible: %+v", current)
	}
	if !strings.Contains(current.ReplayNote, "no verified game or bye for") {
		t.Errorf("expected reason, got %q", current.ReplayNote)
	}
	if got, _ := models.ReplayProjections(db, "2026", 13, "rotowire", mon); got != nil {
		t.Errorf("unverified capture leaked into replay: %+v", got)
	}
}

func TestCaptureProjections_RetryIsIdempotent(t *testing.T) {
	db := newProjectionTestDB(t)
	seedSplitSlate(t, db, true)
	srv := projectionServer(t, slateRows(), nil)
	pa := newProjectionActivities(db, srv, thu.Add(-3*time.Hour))

	first, err := pa.CaptureProjections(context.Background(), captureParams("run-1:13", 13, 13))
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	pa.Now = func() time.Time { return thu.Add(-2 * time.Hour) }
	second, err := pa.CaptureProjections(context.Background(), captureParams("run-1:13", 13, 13))
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if !second.Idempotent || second.CaptureID != first.CaptureID || !second.CapturedAt.Equal(first.CapturedAt) {
		t.Errorf("retry should return the first capture: first=%+v second=%+v", first, second)
	}
	var captures, rows int64
	db.Model(&models.SleeperProjectionCapture{}).Count(&captures)
	db.Model(&models.SleeperPlayerProjection{}).Count(&rows)
	if captures != 1 || rows != 10 {
		t.Errorf("captures=%d rows=%d, want 1/10", captures, rows)
	}
}

func TestCaptureProjections_RejectsMalformedResponses(t *testing.T) {
	dup := slateRows()
	dup = append(dup, projectionRow("sea1", "rotowire", "WR", "SEA", "g-early", map[string]any{"pts_ppr": 1.0}))
	wrongWeek := slateRows()
	wrongWeek[0]["week"] = 14

	for name, tc := range map[string]struct {
		rows []projRow
		want string
	}{
		"empty":      {rows: []projRow{}, want: "empty projection response"},
		"duplicate":  {rows: dup, want: "duplicate row for player sea1 company rotowire"},
		"wrong week": {rows: wrongWeek, want: "week 14"},
	} {
		t.Run(name, func(t *testing.T) {
			db := newProjectionTestDB(t)
			srv := projectionServer(t, tc.rows, nil)
			pa := newProjectionActivities(db, srv, thu)
			_, err := pa.CaptureProjections(context.Background(), captureParams("k", 13, 13))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
			var n int64
			db.Model(&models.SleeperProjectionCapture{}).Count(&n)
			if n != 0 {
				t.Errorf("malformed response published %d captures", n)
			}
		})
	}
}

// Both streams publish together: if the status write fails, no projections are
// stored and the activity error, which the workflows report, says why.
func TestCaptureProjections_StatusWriteFailureRollsBackCapture(t *testing.T) {
	db := newProjectionTestDB(t)
	seedSplitSlate(t, db, true)
	if err := db.Migrator().DropTable(&models.SleeperPlayerStatusObservation{}); err != nil {
		t.Fatal(err)
	}
	pa := newProjectionActivities(db, projectionServer(t, slateRows(), nil), thu.Add(-time.Hour))
	_, err := pa.CaptureProjections(context.Background(), activities.CaptureProjectionsParams{
		CaptureKey: "run:1", Season: "2026", Week: 13, CurrentWeek: 13, Trigger: models.ProjectionTriggerPregame,
	})
	if err == nil || !strings.Contains(err.Error(), "write player status") {
		t.Fatalf("error %v, want a player status write failure", err)
	}
	var captures, rows int64
	db.Model(&models.SleeperProjectionCapture{}).Count(&captures)
	db.Model(&models.SleeperPlayerProjection{}).Count(&rows)
	if captures != 0 || rows != 0 {
		t.Errorf("captures=%d rows=%d after failed status write, want 0/0", captures, rows)
	}
}

func TestPruneProjectionCaptures_KeepsReplayEligible(t *testing.T) {
	db := newProjectionTestDB(t)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	yes, no := true, false
	for i, c := range []struct {
		age      time.Duration
		eligible *bool
	}{
		{100 * 24 * time.Hour, nil},  // old future-week capture: pruned
		{100 * 24 * time.Hour, &no},  // old unverified capture: pruned
		{100 * 24 * time.Hour, &yes}, // old replay capture: kept
		{10 * 24 * time.Hour, nil},   // recent: kept
	} {
		capture := models.SleeperProjectionCapture{
			CaptureKey: string(rune('a' + i)), Season: "2026", TargetWeek: 13,
			CapturedAt: now.Add(-c.age), Source: "sleeper", Trigger: models.ProjectionTriggerDailySweep,
			WeekPhase: models.WeekPhaseFuture, ReplayEligible: c.eligible,
			CompanyCounts: json.RawMessage(`{}`), MissingCompanies: json.RawMessage(`[]`),
		}
		db.Create(&capture)
		db.Create(&models.SleeperPlayerProjection{CaptureID: capture.ID, SleeperPlayerID: "p", Company: "rotowire", RowKind: models.ProjectionRowKindProjection, Position: "QB"})
	}

	pa := &activities.ProjectionActivities{DB: db, RetentionDays: 90, Now: func() time.Time { return now }}
	n, err := pa.PruneProjectionCaptures(context.Background())
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if n != 2 {
		t.Errorf("pruned %d, want 2", n)
	}
	var captures, rows int64
	db.Model(&models.SleeperProjectionCapture{}).Count(&captures)
	db.Model(&models.SleeperPlayerProjection{}).Count(&rows)
	if captures != 2 || rows != 2 {
		t.Errorf("captures=%d rows=%d after prune, want 2/2", captures, rows)
	}
}

func TestListDueKickoffWindows_FollowsScheduleAndCoverage(t *testing.T) {
	db := newProjectionTestDB(t)
	seedSplitSlate(t, db, true)
	ctx := context.Background()
	srv := projectionServer(t, slateRows(), nil)
	partial := projectionServer(t, slateRows()[2:], nil) // no Thursday game
	metadataRows := slateRows()
	for _, r := range metadataRows[:2] {
		r["stats"] = map[string]any{"adp_dd_ppr": 1000.0}
	}
	metadataOnly := projectionServer(t, metadataRows, nil)
	companies := []string{"rotowire"}
	dueAt := func(now time.Time) []activities.KickoffWindow {
		t.Helper()
		pa := newProjectionActivities(db, srv, now)
		pa.Companies = companies
		due, err := pa.ListDueKickoffWindows(ctx)
		if err != nil {
			t.Fatalf("ListDueKickoffWindows: %v", err)
		}
		return due
	}
	wantDue := func(when string, now time.Time, want int) {
		t.Helper()
		if due := dueAt(now); len(due) != want {
			t.Errorf("%s: due %+v, want %d", when, due, want)
		}
	}

	wantDue("61 minutes out", thu.Add(-61*time.Minute), 0)
	wantDue("60 minutes out", thu.Add(-60*time.Minute), 1)
	wantDue("at kickoff", thu, 0)

	// An earlier sweep does not replace the scheduled pregame fetch.
	if _, err := newProjectionActivities(db, srv, thu.Add(-90*time.Minute)).CaptureProjections(ctx, captureParams("sweep", 13, 13)); err != nil {
		t.Fatal(err)
	}
	wantDue("after an earlier sweep", thu.Add(-60*time.Minute), 1)

	// A capture without the window's game leaves it due for the next run.
	if _, err := newProjectionActivities(db, partial, thu.Add(-60*time.Minute)).CaptureProjections(ctx, captureParams("partial", 13, 13)); err != nil {
		t.Fatal(err)
	}
	wantDue("after a partial capture", thu.Add(-55*time.Minute), 1)

	// So does one whose rows for the game hold no projection.
	if _, err := newProjectionActivities(db, metadataOnly, thu.Add(-58*time.Minute)).CaptureProjections(ctx, captureParams("metadata", 13, 13)); err != nil {
		t.Fatal(err)
	}
	wantDue("after a metadata-only capture", thu.Add(-55*time.Minute), 1)

	if _, err := newProjectionActivities(db, srv, thu.Add(-55*time.Minute)).CaptureProjections(ctx, captureParams("full", 13, 13)); err != nil {
		t.Fatal(err)
	}
	wantDue("after a covering capture", thu.Add(-50*time.Minute), 0)
	companies = []string{"rotowire", "numberfire"}
	wantDue("while a configured company is missing", thu.Add(-50*time.Minute), 1)
	companies = []string{"rotowire"}

	// The kickoff moves: the old coverage no longer counts.
	moved := thu.Add(30 * time.Minute)
	db.Model(&models.NFLKickoff{}).Where("team IN ?", []string{"GB", "DET"}).Update("kickoff_at", moved)
	if due := dueAt(thu.Add(-30 * time.Minute)); len(due) != 1 || !due[0].KickoffAt.Equal(moved) {
		t.Errorf("after kickoff moved: due %+v, want %s", due, moved)
	}

	db.Model(&models.NFLKickoff{}).Where("team IN ?", []string{"GB", "DET"}).Update("verified", false)
	wantDue("provisional kickoff", thu.Add(-30*time.Minute), 0)
}

func replayIDs(t *testing.T, db *gorm.DB, company string, asOf time.Time) map[string]float64 {
	t.Helper()
	rows, err := models.ReplayProjections(db, "2026", 13, company, asOf)
	if err != nil {
		t.Fatalf("ReplayProjections: %v", err)
	}
	got := map[string]float64{}
	for _, r := range rows {
		if r.PtsPPR != nil {
			got[r.SleeperPlayerID] = *r.PtsPPR
		}
	}
	return got
}

func TestCaptureProjections_ConflictingGameIdentityIsNotReplayable(t *testing.T) {
	// GB played Thursday. Each case tries to get a Sunday-afternoon capture
	// to treat a conflicting game as not yet started.
	stats := map[string]any{"pts_ppr": 33.0, "pass_yd": 300.0}
	for name, tc := range map[string]struct {
		rows   func() []projRow
		slate  func(*gorm.DB)
		gameID string
	}{
		"started team carries a later game's ID": {
			rows: func() []projRow {
				return append([]projRow{projectionRow("leak", "rotowire", "QB", "GB", "g-mon", stats)}, slateRows()...)
			},
			gameID: "g-mon",
		},
		"row names a different opponent": {
			rows: func() []projRow {
				r := projectionRow("leak", "rotowire", "QB", "PHI", "g-mon", stats)
				r["opponent"] = "GB"
				return append(slateRows(), r)
			},
			gameID: "g-mon",
		},
		"row has no team": {
			rows: func() []projRow {
				return append(slateRows(), projectionRow("leak", "rotowire", "QB", "", "g-mon", stats))
			},
			gameID: "g-mon",
		},
		"two IDs for one matchup": {
			rows: func() []projRow {
				return append(slateRows(), projectionRow("leak", "rotowire", "QB", "PHI", "g-mon-2", stats))
			},
			gameID: "g-mon-2",
		},
		"teams disagree on kickoff": {
			rows: func() []projRow {
				return append(slateRows(), projectionRow("leak", "rotowire", "QB", "PHI", "g-mon", stats))
			},
			slate: func(db *gorm.DB) {
				db.Model(&models.NFLKickoff{}).Where("team = ?", "NYG").Update("kickoff_at", mon.Add(time.Hour))
			},
			gameID: "g-mon",
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := newProjectionTestDB(t)
			seedSplitSlate(t, db, true)
			if tc.slate != nil {
				tc.slate(db)
			}
			pa := newProjectionActivities(db, projectionServer(t, tc.rows(), nil), sunEarl.Add(90*time.Minute))
			if _, err := pa.CaptureProjections(context.Background(), captureParams("k", 13, 13)); err != nil {
				t.Fatalf("CaptureProjections: %v", err)
			}
			var g models.SleeperProjectionCaptureGame
			if err := db.Where("game_id = ?", tc.gameID).First(&g).Error; err != nil {
				t.Fatalf("load game: %v", err)
			}
			if g.ReplayEligible == nil || *g.ReplayEligible {
				t.Errorf("conflicting game is replay-eligible: %+v", g)
			}
			if _, ok := replayIDs(t, db, "rotowire", mon)["leak"]; ok {
				t.Error("conflicting forecast reached replay")
			}
		})
	}
}

func TestCaptureProjections_PartialFeedDoesNotSkipUnfinishedWeek(t *testing.T) {
	db := newProjectionTestDB(t)
	seedSplitSlate(t, db, true)
	pa := newProjectionActivities(db, projectionServer(t, slateRows()[:2], nil), thu.Add(12*time.Hour))

	res, err := pa.CaptureProjections(context.Background(), captureParams("k", 13, 13))
	if err != nil {
		t.Fatalf("CaptureProjections: %v", err)
	}
	if res.Skipped || res.WeekPhase != models.WeekPhaseInProgress {
		t.Fatalf("Thursday-only feed must not finish a week with Sunday and Monday games: %+v", res)
	}
	if res.ReplayEligible == nil || *res.ReplayEligible {
		t.Errorf("capture with only started games must not be replay-eligible: %+v", res)
	}
}

func TestCaptureProjections_IncompleteSlateNeverFinishesWeek(t *testing.T) {
	db := newProjectionTestDB(t)
	seedSplitSlate(t, db, true)
	db.Where("team IN ?", []string{"NYG", "PHI"}).Delete(&models.NFLKickoff{})
	// Neither the feed nor the slate mentions the Monday game.
	pa := newProjectionActivities(db, projectionServer(t, slateRows()[:7], nil), sunLate.Add(time.Hour))

	res, err := pa.CaptureProjections(context.Background(), captureParams("k", 13, 13))
	if err != nil {
		t.Fatalf("CaptureProjections: %v", err)
	}
	if res.Skipped || res.WeekPhase != models.WeekPhaseUnverified {
		t.Fatalf("week with unaccounted teams must be unverified, not finished: %+v", res)
	}
}

func TestReportProjectionHealth_RequiresEligibleCoverageAtKickoff(t *testing.T) {
	metadataOnly := slateRows()
	for _, r := range metadataOnly[:2] {
		r["stats"] = map[string]any{"adp_dd_ppr": 1000.0}
	}
	for name, tc := range map[string]struct {
		rows       []projRow
		wantMissed int
	}{
		"covered":                      {rows: slateRows(), wantMissed: 0},
		"game absent from capture":     {rows: slateRows()[2:], wantMissed: 1},
		"game has only metadata rows":  {rows: metadataOnly, wantMissed: 1},
		"game ID conflicts with slate": {rows: append(slateRows(), projectionRow("x", "rotowire", "QB", "PHI", "g-thu", map[string]any{"pts_ppr": 1.0})), wantMissed: 1},
	} {
		t.Run(name, func(t *testing.T) {
			db := newProjectionTestDB(t)
			seedSplitSlate(t, db, true)
			pa := newProjectionActivities(db, projectionServer(t, tc.rows, nil), thu.Add(-time.Hour))
			pa.Companies = []string{"rotowire"}
			if _, err := pa.CaptureProjections(context.Background(), captureParams("k", 13, 13)); err != nil {
				t.Fatalf("CaptureProjections: %v", err)
			}
			pa.Now = func() time.Time { return thu.Add(time.Hour) }
			health, err := pa.ReportProjectionHealth(context.Background(), activities.ProjectionHealthParams{Season: "2026", Weeks: []int{13}})
			if err != nil {
				t.Fatalf("ReportProjectionHealth: %v", err)
			}
			if len(health.MissedWindows) != tc.wantMissed {
				t.Errorf("missed windows %+v, want %d", health.MissedWindows, tc.wantMissed)
			}
		})
	}
}

func TestReplayProjections_PicksLatestEligibleCapturePerGameAndCompany(t *testing.T) {
	db := newProjectionTestDB(t)
	seedSplitSlate(t, db, true)
	ctx := context.Background()

	early := newProjectionActivities(db, projectionServer(t, slateRows(), nil), thu.Add(-time.Hour))
	if _, err := early.CaptureProjections(ctx, captureParams("thu", 13, 13)); err != nil {
		t.Fatalf("Thursday capture: %v", err)
	}
	// Sunday's capture rewrites Thursday's forecast after the game, revises a
	// Sunday player, and no longer carries numberfire.
	revised := append(slateRows()[:3:3], slateRows()[4:]...)
	revised[0]["stats"] = map[string]any{"pts_ppr": 99.0}
	revised[2]["stats"] = map[string]any{"pts_ppr": 30.0}
	late := newProjectionActivities(db, projectionServer(t, revised, nil), sunEarl.Add(-time.Hour))
	if _, err := late.CaptureProjections(ctx, captureParams("sun", 13, 13)); err != nil {
		t.Fatalf("Sunday capture: %v", err)
	}

	rw := replayIDs(t, db, "rotowire", mon)
	if rw["gb1"] != 20.5 {
		t.Errorf("gb1 = %v, want Thursday's pregame 20.5", rw["gb1"])
	}
	if rw["sea1"] != 30 {
		t.Errorf("sea1 = %v, want Sunday's revised 30", rw["sea1"])
	}
	if nf := replayIDs(t, db, "numberfire", mon); nf["sea1"] != 25 {
		t.Errorf("numberfire sea1 = %v, want 25 from its latest capture", nf["sea1"])
	}
	if got := replayIDs(t, db, "rotowire", thu); got["sea1"] != 28.43 {
		t.Errorf("as of Thursday sea1 = %v, want 28.43", got["sea1"])
	}
}

func TestCaptureProjections_NestedPlayerIDMustAgree(t *testing.T) {
	for nested, wantErr := range map[string]bool{"gb1": false, "other": true} {
		t.Run(nested, func(t *testing.T) {
			db := newProjectionTestDB(t)
			seedSplitSlate(t, db, true)
			rows := slateRows()
			rows[0]["player"].(map[string]any)["player_id"] = nested
			pa := newProjectionActivities(db, projectionServer(t, rows, nil), thu.Add(-time.Hour))
			_, err := pa.CaptureProjections(context.Background(), captureParams("k", 13, 13))
			if (err != nil) != wantErr {
				t.Fatalf("nested player_id %q: err=%v, want error %v", nested, err, wantErr)
			}
		})
	}
}

func TestReplayProjections_RechecksCurrentSchedule(t *testing.T) {
	gbDet := []string{"GB", "DET"}
	update := func(col string, val any) func(*gorm.DB) error {
		return func(db *gorm.DB) error {
			return db.Model(&models.NFLKickoff{}).Where("team IN ?", gbDet).Update(col, val).Error
		}
	}
	// Forecasts of 20.5 and 99 were captured two hours and one hour before
	// the kickoff stored at the time. want 0 means no forecast.
	for name, tc := range map[string]struct {
		change func(*gorm.DB) error
		want   float64
	}{
		"unchanged":                       {change: func(*gorm.DB) error { return nil }, want: 99},
		"kickoff moved between captures":  {change: update("kickoff_at", thu.Add(-75*time.Minute)), want: 20.5},
		"kickoff moved to a capture time": {change: update("kickoff_at", thu.Add(-time.Hour)), want: 20.5},
		"kickoff moved before both":       {change: update("kickoff_at", thu.Add(-3*time.Hour)), want: 0},
		"kickoff moved later":             {change: update("kickoff_at", thu.Add(time.Hour)), want: 99},
		"kickoff no longer confirmed":     {change: update("verified", false), want: 0},
		"game removed from the week":      {change: func(db *gorm.DB) error { return db.Where("team IN ?", gbDet).Delete(&models.NFLKickoff{}).Error }, want: 0},
		"one team's kickoff moved earlier": {change: func(db *gorm.DB) error {
			return db.Model(&models.NFLKickoff{}).Where("team = ?", "DET").Update("kickoff_at", thu.Add(-3*time.Hour)).Error
		}, want: 0},
		"opponent changed": {change: func(db *gorm.DB) error {
			return db.Model(&models.NFLKickoff{}).Where("team = ?", "DET").Update("opponent", "DAL").Error
		}, want: 0},
	} {
		t.Run(name, func(t *testing.T) {
			db := newProjectionTestDB(t)
			seedSplitSlate(t, db, true)
			for _, c := range []struct {
				key string
				pts float64
				at  time.Time
			}{{"first", 20.5, thu.Add(-2 * time.Hour)}, {"second", 99, thu.Add(-time.Hour)}} {
				rows := slateRows()
				rows[0]["stats"] = map[string]any{"pts_ppr": c.pts}
				pa := newProjectionActivities(db, projectionServer(t, rows, nil), c.at)
				if _, err := pa.CaptureProjections(context.Background(), captureParams(c.key, 13, 13)); err != nil {
					t.Fatalf("capture %s: %v", c.key, err)
				}
			}
			if err := tc.change(db); err != nil {
				t.Fatalf("change schedule: %v", err)
			}

			got := replayIDs(t, db, "rotowire", mon)
			if got["gb1"] != tc.want {
				t.Errorf("gb1 = %v, want %v", got["gb1"], tc.want)
			}
			if got["sea1"] != 28.43 {
				t.Errorf("sea1 = %v, want 28.43: another game's change must not affect it", got["sea1"])
			}
			// The original judgement stays for audit.
			var games []models.SleeperProjectionCaptureGame
			db.Where("game_id = ?", "g-thu").Find(&games)
			if len(games) != 2 {
				t.Fatalf("got %d Thursday game records, want 2", len(games))
			}
			for _, g := range games {
				if g.ReplayEligible == nil || !*g.ReplayEligible || g.KickoffAt == nil || !g.KickoffAt.Equal(thu) {
					t.Errorf("stored cutoff changed: %+v", g)
				}
			}
		})
	}
}

func TestReplayProjections_MetadataOnlyClearsButAbsenceFallsBack(t *testing.T) {
	metadata := map[string]any{"adp_dd_ppr": 1000.0}
	onePlayer := slateRows()
	onePlayer[0]["stats"] = metadata
	wholeGame := slateRows()
	wholeGame[0]["stats"], wholeGame[1]["stats"] = metadata, metadata

	for name, tc := range map[string]struct {
		newer     []projRow
		gb1, det1 float64 // 0 means no forecast
	}{
		"one player metadata-only":     {newer: onePlayer, gb1: 0, det1: 11},
		"every row metadata-only":      {newer: wholeGame, gb1: 0, det1: 0},
		"company absent from the game": {newer: slateRows()[2:], gb1: 20.5, det1: 11},
	} {
		t.Run(name, func(t *testing.T) {
			db := newProjectionTestDB(t)
			seedSplitSlate(t, db, true)
			for i, rows := range [][]projRow{slateRows(), tc.newer} {
				pa := newProjectionActivities(db, projectionServer(t, rows, nil), thu.Add(time.Duration(i-2)*time.Hour))
				if _, err := pa.CaptureProjections(context.Background(), captureParams(string(rune('a'+i)), 13, 13)); err != nil {
					t.Fatalf("capture %d: %v", i, err)
				}
			}
			got := replayIDs(t, db, "rotowire", thu)
			if got["gb1"] != tc.gb1 || got["det1"] != tc.det1 {
				t.Errorf("gb1=%v det1=%v, want %v and %v", got["gb1"], got["det1"], tc.gb1, tc.det1)
			}
		})
	}
}

// A schedule replacement that commits between the capture's kickoff and bye
// reads must not combine one schedule's kickoffs with the other's byes.
func TestCaptureProjections_ReadsOneScheduleSnapshot(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; snapshot isolation needs Postgres")
	}
	scopedDSN := testutil.NewPGSchema(t, dsn, "projection_snapshot_test")
	if err := dbmigrate.Run(scopedDSN, migrations.FS, "up", nil); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	db, writer := testutil.OpenGORM(t, scopedDSN), testutil.OpenGORM(t, scopedDSN)
	seedSplitSlate(t, writer, true)

	capturedAt := thu.Add(-30 * time.Minute)
	var next kickoffs.Schedule
	writer.Find(&next.Kickoffs)
	writer.Find(&next.Byes)
	// The new schedule is complete, but every game has already started.
	for i := range next.Kickoffs {
		next.Kickoffs[i].KickoffAt = capturedAt.Add(-time.Hour)
	}
	// The old one has games still to come, but is missing a bye.
	if err := writer.Where("team = ?", "ARI").Delete(&models.NFLTeamBye{}).Error; err != nil {
		t.Fatal(err)
	}

	var once sync.Once
	var replaceErr error
	replaced := false
	if err := db.Callback().Query().After("gorm:query").Register("test:replace_schedule", func(tx *gorm.DB) {
		if tx.Statement.Table == "nfl_kickoffs" {
			once.Do(func() {
				replaceErr = kickoffs.Replace(writer, next)
				replaced = true
			})
		}
	}); err != nil {
		t.Fatal(err)
	}

	pa := newProjectionActivities(db, projectionServer(t, slateRows(), nil), capturedAt)
	res, err := pa.CaptureProjections(context.Background(), captureParams("k", 13, 13))
	if err != nil {
		t.Fatalf("CaptureProjections: %v", err)
	}
	if !replaced || replaceErr != nil {
		t.Fatalf("schedule replacement: ran=%v err=%v", replaced, replaceErr)
	}
	if res.WeekPhase != models.WeekPhaseUnverified || res.ReplayEligible == nil || *res.ReplayEligible {
		t.Errorf("capture mixed two schedules: %+v", res)
	}
}

func TestNewProjectionActivitiesFromEnv_RetentionIsOptIn(t *testing.T) {
	for _, c := range []struct {
		env  string
		want int
	}{{"", 0}, {"90", 90}} {
		t.Setenv("PROJECTION_RETENTION_DAYS", c.env)
		pa, err := activities.NewProjectionActivitiesFromEnv(nil, nil)
		if err != nil {
			t.Fatalf("env %q: %v", c.env, err)
		}
		if pa.RetentionDays != c.want {
			t.Errorf("env %q: RetentionDays = %d, want %d", c.env, pa.RetentionDays, c.want)
		}
	}
}
