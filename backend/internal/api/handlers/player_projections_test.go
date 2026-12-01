package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"backend/internal/database"
	"backend/internal/models"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newPlayerProjectionsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.Player{}, &models.SleeperProjectionCapture{}, &models.SleeperPlayerProjection{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	if err := db.Create(&models.Player{SleeperID: "p1", Name: "Player One"}).Error; err != nil {
		t.Fatalf("create player: %v", err)
	}
	original := database.DB
	database.DB = db
	t.Cleanup(func() { database.DB = original })
	return db
}

// seedCapture stores a capture holding another player's row from company, plus
// any rows given, so a capture without p1 still counts as a real response.
func seedCapture(t *testing.T, db *gorm.DB, trigger string, week int, at time.Time, company string, rows ...models.SleeperPlayerProjection) {
	t.Helper()
	capture := models.SleeperProjectionCapture{
		CaptureKey: fmt.Sprintf("%s:%d:%d:%s", trigger, week, at.UnixNano(), company),
		Season:     "2026", TargetWeek: week, CapturedAt: at.UTC(), Source: "sleeper", Trigger: trigger,
		WeekPhase: models.WeekPhaseFuture, CompanyCounts: json.RawMessage(`{}`), MissingCompanies: json.RawMessage(`[]`),
	}
	if err := db.Create(&capture).Error; err != nil {
		t.Fatalf("create capture: %v", err)
	}
	rows = append(rows, models.SleeperPlayerProjection{
		SleeperPlayerID: "other", Company: company, RowKind: models.ProjectionRowKindProjection, Position: "QB",
	})
	for i := range rows {
		rows[i].CaptureID = capture.ID
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("create rows: %v", err)
	}
}

func p1Projection(points float64) models.SleeperPlayerProjection {
	return models.SleeperPlayerProjection{
		SleeperPlayerID: "p1", Company: "rotowire", RowKind: models.ProjectionRowKindProjection,
		Position: "WR", PtsPPR: &points,
	}
}

func getPlayerProjections(t *testing.T, id string) (int, PlayerProjectionsResponse) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/players/:id/projections", GetPlayerProjections)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/players/"+id+"/projections", nil))
	var resp PlayerProjectionsResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal %s: %v", w.Body.String(), err)
		}
	}
	return w.Code, resp
}

func TestGetPlayerProjections_LatestCapturePerRemainingWeek(t *testing.T) {
	db := newPlayerProjectionsTestDB(t)
	sweep := time.Now().UTC().Add(-6 * time.Hour).Truncate(time.Second)
	lastWeek := sweep.AddDate(0, 0, -7)
	const daily = models.ProjectionTriggerDailySweep

	// Last week's sweep covered weeks 12-16, so week 12 is now over.
	for week := 12; week <= 16; week++ {
		seedCapture(t, db, daily, week, lastWeek, "rotowire", p1Projection(float64(week)))
	}
	// Today's sweep starts at 13. Week 16 failed, so its older capture stands.
	seedCapture(t, db, daily, 13, sweep, "rotowire", p1Projection(20))
	// p1 is missing from week 14 and metadata-only in 15. Neither may fall
	// back to last week's number.
	seedCapture(t, db, daily, 14, sweep.Add(time.Minute), "rotowire")
	seedCapture(t, db, daily, 15, sweep.Add(2*time.Minute), "rotowire", models.SleeperPlayerProjection{
		SleeperPlayerID: "p1", Company: "rotowire", RowKind: models.ProjectionRowKindMetadataOnly, Position: "WR",
	})
	// A later pregame capture replaces the sweep's week 13 number. A newer one
	// without rotowire rows doesn't. A late capture of week 12 doesn't reopen it.
	pregame := sweep.Add(time.Hour)
	seedCapture(t, db, models.ProjectionTriggerPregame, 13, pregame, "rotowire", p1Projection(21.5))
	seedCapture(t, db, models.ProjectionTriggerPregame, 13, pregame.Add(time.Minute), "other_co")
	seedCapture(t, db, models.ProjectionTriggerManual, 12, pregame, "rotowire", p1Projection(99))

	code, resp := getPlayerProjections(t, "1")
	if code != http.StatusOK {
		t.Fatalf("status %d, want 200", code)
	}
	if resp.Season != "2026" || resp.Scoring != "ppr" {
		t.Errorf("season=%q scoring=%q, want 2026/ppr", resp.Season, resp.Scoring)
	}
	pts := func(v float64) *float64 { return &v }
	want := []PlayerWeekProjection{
		{Week: 13, ProjectedPoints: pts(21.5), CapturedAt: pregame},
		{Week: 14, CapturedAt: sweep.Add(time.Minute)},
		{Week: 15, CapturedAt: sweep.Add(2 * time.Minute)},
		{Week: 16, ProjectedPoints: pts(16), CapturedAt: lastWeek},
	}
	if len(resp.Weeks) != len(want) {
		t.Fatalf("got %d weeks %+v, want %d", len(resp.Weeks), resp.Weeks, len(want))
	}
	for i, w := range want {
		got := resp.Weeks[i]
		samePoints := (got.ProjectedPoints == nil) == (w.ProjectedPoints == nil) &&
			(w.ProjectedPoints == nil || *got.ProjectedPoints == *w.ProjectedPoints)
		if got.Week != w.Week || !samePoints || !got.CapturedAt.Equal(w.CapturedAt) {
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(w)
			t.Errorf("weeks[%d] = %s, want %s", i, gotJSON, wantJSON)
		}
	}
}

func TestGetPlayerProjections_StaleSweepShowsNoUpcomingWeeks(t *testing.T) {
	db := newPlayerProjectionsTestDB(t)
	old := time.Now().UTC().AddDate(0, 0, -8)
	seedCapture(t, db, models.ProjectionTriggerDailySweep, 18, old, "rotowire", p1Projection(10))

	code, resp := getPlayerProjections(t, "1")
	if code != http.StatusOK || resp.Weeks == nil || len(resp.Weeks) != 0 {
		t.Errorf("status=%d weeks=%+v, want 200 and an empty list", code, resp.Weeks)
	}
}

func TestGetPlayerProjections_UnlinkedAndInvalidPlayers(t *testing.T) {
	db := newPlayerProjectionsTestDB(t)
	if err := db.Create(&models.Player{Name: "No Sleeper ID", ESPNID: 2}).Error; err != nil {
		t.Fatalf("create player: %v", err)
	}
	if code, resp := getPlayerProjections(t, "2"); code != http.StatusOK || resp.Weeks == nil || len(resp.Weeks) != 0 {
		t.Errorf("unlinked: status=%d weeks=%+v, want 200 and an empty list", code, resp.Weeks)
	}
	if code, _ := getPlayerProjections(t, "999"); code != http.StatusNotFound {
		t.Errorf("unknown player: status %d, want 404", code)
	}
	if code, _ := getPlayerProjections(t, "abc"); code != http.StatusBadRequest {
		t.Errorf("invalid ID: status %d, want 400", code)
	}
}
