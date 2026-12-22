package handlers

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"backend/internal/database"
	"backend/internal/models"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

var tradeEvalTestNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// newTradeEvalTestDB seeds two leagues with snapshots. League 1 has teams 1
// and 2, one unresolved ESPN player (999) and a deadline before now; league 2
// has teams 3 and 4. Week 14 has been played and week 15 is untouched; only
// week 15 has a rotowire capture, and both leagues end in week 16.
func newTradeEvalTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.Player{}, &models.Team{}, &models.TeamNameHistory{}, &models.EspnRosterSnapshot{},
		&models.SleeperProjectionCapture{}, &models.SleeperPlayerProjection{},
		&models.NFLKickoff{}, &models.NFLTeamBye{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	for _, team := range []models.Team{{ID: 1, Name: "Alpha", LeagueID: 1, ESPNID: 1}, {ID: 2, Name: "Bravo", LeagueID: 1, ESPNID: 2},
		{ID: 3, Name: "Charlie", LeagueID: 2, ESPNID: 1}, {ID: 4, Name: "Delta", LeagueID: 2, ESPNID: 2}} {
		if err := db.Create(&team).Error; err != nil {
			t.Fatalf("create team: %v", err)
		}
	}
	for _, p := range []models.Player{
		{ESPNID: 101, SleeperID: "s101", Name: "QB One", Position: "QB", Team: "KC"},
		{ESPNID: 102, SleeperID: "s102", Name: "RB One", Position: "RB", Team: "BUF"},
		{ESPNID: 103, SleeperID: "s103", Name: "RB Bench", Position: "RB", Team: "MIA"},
		{ESPNID: 201, SleeperID: "s201", Name: "QB Two", Position: "QB", Team: "DAL"},
		{ESPNID: 202, SleeperID: "s202", Name: "RB Two", Position: "RB", Team: "SF"},
	} {
		if err := db.Create(&p).Error; err != nil {
			t.Fatalf("create player: %v", err)
		}
	}
	deadline := tradeEvalTestNow.Add(-24 * time.Hour)
	rosters := func(a, b uint) string {
		return fmt.Sprintf(`[
			{"team_id":%d,"players":[
				{"espn_id":101,"lineup_slot_id":0,"eligible_slot_ids":[0,20,21]},
				{"espn_id":102,"lineup_slot_id":2,"eligible_slot_ids":[2,23,20,21]},
				{"espn_id":103,"lineup_slot_id":20,"eligible_slot_ids":[2,23,20,21]},
				{"espn_id":999,"lineup_slot_id":20,"eligible_slot_ids":[4,23,20,21]}]},
			{"team_id":%d,"players":[
				{"espn_id":201,"lineup_slot_id":0,"eligible_slot_ids":[0,20,21]},
				{"espn_id":202,"lineup_slot_id":2,"eligible_slot_ids":[2,23,20,21]}]}]`, a, b)
	}
	for _, snap := range []models.EspnRosterSnapshot{
		{LeagueID: 1, Season: 2026, CaptureKey: "l1", CapturedAt: tradeEvalTestNow.Add(-time.Hour), FinalScoringWeek: 16,
			TradeDeadlineAt: &deadline, Rosters: json.RawMessage(rosters(1, 2))},
		{LeagueID: 2, Season: 2026, CaptureKey: "l2", CapturedAt: tradeEvalTestNow.Add(-2 * time.Hour), FinalScoringWeek: 16,
			Rosters: json.RawMessage(rosters(3, 4))},
	} {
		snap.SlotCounts = json.RawMessage(`{"0":1,"2":1,"20":3,"21":1}`)
		snap.ScoringItems = json.RawMessage(`[]`)
		if err := db.Create(&snap).Error; err != nil {
			t.Fatalf("create snapshot: %v", err)
		}
	}
	for week, kickoff := range map[int]time.Time{14: tradeEvalTestNow.Add(-96 * time.Hour), 15: tradeEvalTestNow.Add(72 * time.Hour)} {
		for _, team := range models.NFLTeams {
			db.Create(&models.NFLKickoff{Season: "2026", Week: week, Team: team, Opponent: "X", KickoffAt: kickoff, Verified: true, Source: "test"})
		}
	}
	capture := models.SleeperProjectionCapture{CaptureKey: "w15", Season: "2026", TargetWeek: 15,
		CapturedAt: tradeEvalTestNow.Add(-2 * time.Hour), Source: "sleeper", Trigger: models.ProjectionTriggerDailySweep,
		WeekPhase: models.WeekPhaseFuture, CompanyCounts: json.RawMessage(`{}`), MissingCompanies: json.RawMessage(`[]`)}
	if err := db.Create(&capture).Error; err != nil {
		t.Fatalf("create capture: %v", err)
	}
	for id, v := range map[string]float64{"s101": 20, "s102": 12, "s103": 9, "s201": 18, "s202": 15} {
		half, std := v-1, v-2
		row := models.SleeperPlayerProjection{CaptureID: capture.ID, SleeperPlayerID: id, Company: "rotowire",
			RowKind: models.ProjectionRowKindProjection, Position: "QB", PtsPPR: &v, PtsHalfPPR: &half, PtsStd: &std}
		if err := db.Create(&row).Error; err != nil {
			t.Fatalf("create projection: %v", err)
		}
	}

	original, originalNow := database.DB, tradeEvalNow
	database.DB = db
	tradeEvalNow = func() time.Time { return tradeEvalTestNow }
	t.Cleanup(func() { database.DB, tradeEvalNow = original, originalNow })
	return db
}

func tradeEvalRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/leagues/:leagueId/roster-snapshot", GetRosterSnapshot)
	r.POST("/leagues/:leagueId/trade-evaluations", CreateTradeEvaluation)
	return r
}

func getRosterSnapshot(t *testing.T, league string) (int, RosterSnapshotResponse) {
	t.Helper()
	w := httptest.NewRecorder()
	tradeEvalRouter().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/leagues/"+league+"/roster-snapshot", nil))
	var resp RosterSnapshotResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal %s: %v", w.Body.String(), err)
		}
	}
	return w.Code, resp
}

func postTradeEvaluation(t *testing.T, league, body string) (int, []byte) {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/leagues/"+league+"/trade-evaluations", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	tradeEvalRouter().ServeHTTP(w, req)
	return w.Code, w.Body.Bytes()
}

// selectable returns the IDs of a team's tradeable players from the GET.
func selectable(t *testing.T, resp RosterSnapshotResponse, teamID uint) []uint {
	t.Helper()
	var ids []uint
	for _, team := range resp.Teams {
		if team.TeamID != teamID {
			continue
		}
		for _, p := range team.Players {
			if p.Selectable {
				ids = append(ids, *p.PlayerID)
			}
		}
	}
	return ids
}

func tradeBody(a uint, sendsA []uint, b uint, sendsB []uint, scoring string) string {
	body, _ := json.Marshal(map[string]any{
		"scoring": scoring,
		"teams":   []map[string]any{{"teamId": a, "sends": sendsA}, {"teamId": b, "sends": sendsB}},
	})
	return string(body)
}

func TestRosterSnapshotThenEvaluate(t *testing.T) {
	newTradeEvalTestDB(t)
	code, roster := getRosterSnapshot(t, "1")
	if code != http.StatusOK {
		t.Fatalf("GET roster-snapshot = %d", code)
	}
	if roster.Season != 2026 || len(roster.Teams) != 2 || roster.Teams[0].Name != "Alpha" {
		t.Fatalf("roster = %+v", roster)
	}
	var unresolved *RosterSnapshotPlayer
	for i, p := range roster.Teams[0].Players {
		if p.ESPNID == 999 {
			unresolved = &roster.Teams[0].Players[i]
		}
	}
	if unresolved == nil || unresolved.PlayerID != nil || unresolved.Selectable || unresolved.Slot != "BE" {
		t.Errorf("unresolved player = %+v, want null ID, not selectable, on BE", unresolved)
	}

	// Team 1 sends its starting RB (12) for team 2's RB (15), using IDs from the GET.
	a, b := selectable(t, roster, 1), selectable(t, roster, 2)
	if len(a) != 3 || len(b) != 2 {
		t.Fatalf("selectable = %v / %v", a, b)
	}
	code, body := postTradeEvaluation(t, "1", tradeBody(1, []uint{a[1]}, 2, []uint{b[1]}, "half_ppr"))
	if code != http.StatusOK {
		t.Fatalf("POST = %d: %s", code, body)
	}
	var resp TradeEvaluationResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Horizon.Status != "ok" || resp.Horizon.FirstWeek != 15 || resp.Horizon.LastWeek != 16 {
		t.Errorf("horizon = %+v", resp.Horizon)
	}
	if resp.EvaluatedWeeks != 1 || resp.HorizonWeeks != 2 || resp.Weeks[1].Projections != "unavailable" {
		t.Errorf("evaluated %d of %d, week 16 %q", resp.EvaluatedWeeks, resp.HorizonWeeks, resp.Weeks[1].Projections)
	}
	if resp.Scoring != "half_ppr" || resp.ProjectionCompany != "rotowire" || !resp.RosterCapturedAt.Equal(tradeEvalTestNow.Add(-time.Hour)) {
		t.Errorf("scoring %q company %q captured %v", resp.Scoring, resp.ProjectionCompany, resp.RosterCapturedAt)
	}
	if resp.TradeDeadline.Status != "passed" || !resp.TradeDeadline.Hypothetical {
		t.Errorf("deadline = %+v", resp.TradeDeadline)
	}
	if resp.Teams[0].Name != "Alpha" || resp.Teams[1].Name != "Bravo" {
		t.Errorf("team names = %q, %q", resp.Teams[0].Name, resp.Teams[1].Name)
	}
	// Half PPR: team 1 swaps RB 11 for 14 (+3), team 2 swaps 14 for 11 (-3).
	w := resp.Weeks[0]
	if *w.Teams[0].Change != 3 || *w.Teams[1].Change != -3 || resp.Teams[0].TotalChange != 3 {
		t.Errorf("changes = %v / %v, total %v", *w.Teams[0].Change, *w.Teams[1].Change, resp.Teams[0].TotalChange)
	}
}

func TestTradeEvaluationSecondLeague(t *testing.T) {
	newTradeEvalTestDB(t)
	_, roster := getRosterSnapshot(t, "2")
	a, b := selectable(t, roster, 3), selectable(t, roster, 4)
	code, body := postTradeEvaluation(t, "2", tradeBody(3, []uint{a[0]}, 4, []uint{b[0]}, "ppr"))
	if code != http.StatusOK {
		t.Fatalf("POST = %d: %s", code, body)
	}
	var resp TradeEvaluationResponse
	json.Unmarshal(body, &resp)
	if resp.Teams[0].Name != "Charlie" || resp.TradeDeadline.Status != "unknown" {
		t.Errorf("team %q deadline %+v", resp.Teams[0].Name, resp.TradeDeadline)
	}
}

func TestTradeEvaluationErrors(t *testing.T) {
	newTradeEvalTestDB(t)
	_, roster := getRosterSnapshot(t, "1")
	a, b := selectable(t, roster, 1), selectable(t, roster, 2)
	cases := []struct {
		name, league, body string
		want               int
	}{
		{"malformed body", "1", `{"teams":`, http.StatusBadRequest},
		{"one team", "1", `{"scoring":"ppr","teams":[{"teamId":1,"sends":[1]}]}`, http.StatusBadRequest},
		{"unknown preset", "1", tradeBody(1, a[:1], 2, b[:1], "ten_ppr"), http.StatusBadRequest},
		{"same team", "1", tradeBody(1, a[:1], 1, nil, "ppr"), http.StatusBadRequest},
		{"both empty", "1", tradeBody(1, nil, 2, nil, "ppr"), http.StatusBadRequest},
		{"player sent twice", "1", tradeBody(1, []uint{a[0], a[0]}, 2, nil, "ppr"), http.StatusBadRequest},
		{"invalid league", "x", tradeBody(1, a[:1], 2, nil, "ppr"), http.StatusBadRequest},
		{"league without snapshot", "9", tradeBody(1, a[:1], 2, nil, "ppr"), http.StatusNotFound},
		{"team not in snapshot", "1", tradeBody(1, a[:1], 3, nil, "ppr"), http.StatusUnprocessableEntity},
		{"player not on sending team", "1", tradeBody(1, b[:1], 2, nil, "ppr"), http.StatusUnprocessableEntity},
		{"too large", "1", `{"scoring":"` + string(bytes.Repeat([]byte("x"), 17<<10)) + `"}`, http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if code, body := postTradeEvaluation(t, tc.league, tc.body); code != tc.want {
				t.Errorf("status = %d, want %d: %s", code, tc.want, body)
			}
		})
	}
	if code, _ := getRosterSnapshot(t, "9"); code != http.StatusNotFound {
		t.Errorf("GET roster-snapshot without snapshot = %d, want 404", code)
	}
}

func TestTradeEvaluationHorizonOutcomes(t *testing.T) {
	db := newTradeEvalTestDB(t)
	_, roster := getRosterSnapshot(t, "1")
	body := tradeBody(1, selectable(t, roster, 1)[:1], 2, nil, "ppr")

	// A missing week 15 game makes the schedule unavailable.
	db.Where("week = 15 AND team = ?", "KC").Delete(&models.NFLKickoff{})
	code, raw := postTradeEvaluation(t, "1", body)
	if code != http.StatusServiceUnavailable || !bytes.Contains(raw, []byte(`"schedule_unavailable"`)) || !bytes.Contains(raw, []byte(`"week":15`)) {
		t.Errorf("schedule unavailable: %d %s", code, raw)
	}

	// Past the final week, the season is over: 200 with no weeks.
	db.Model(&models.EspnRosterSnapshot{}).Where("league_id = 1").Update("final_scoring_week", 14)
	code, raw = postTradeEvaluation(t, "1", body)
	var resp TradeEvaluationResponse
	json.Unmarshal(raw, &resp)
	if code != http.StatusOK || resp.Horizon.Status != "season_over" || len(resp.Weeks) != 0 {
		t.Errorf("season over: %d %s", code, raw)
	}
}

func TestTradeEvaluationLimits(t *testing.T) {
	newTradeEvalTestDB(t)
	_, roster := getRosterSnapshot(t, "1")
	body := tradeBody(1, selectable(t, roster, 1)[:1], 2, nil, "ppr")

	for i := 0; i < cap(tradeEvalSlots); i++ {
		tradeEvalSlots <- struct{}{}
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/leagues/1/trade-evaluations", bytes.NewBufferString(body))
	tradeEvalRouter().ServeHTTP(w, req)
	for i := 0; i < cap(tradeEvalSlots); i++ {
		<-tradeEvalSlots
	}
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "1" {
		t.Errorf("full semaphore: %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}

	original := tradeEvalTimeout
	tradeEvalTimeout = 0
	t.Cleanup(func() { tradeEvalTimeout = original })
	if code, raw := postTradeEvaluation(t, "1", body); code != http.StatusServiceUnavailable {
		t.Errorf("expired deadline: %d %s", code, raw)
	}
}

// Four clients can monopolize the public evaluator by sending JSON that
// never finishes. A real server is necessary because httptest.ResponseRecorder
// cannot reproduce a blocked socket read.
func TestSlowTradeEvaluationBodiesReleaseSlots(t *testing.T) {
	newTradeEvalTestDB(t)
	_, roster := getRosterSnapshot(t, "1")
	body := tradeBody(1, selectable(t, roster, 1)[:1], 2, nil, "ppr")

	original := tradeEvalTimeout
	tradeEvalTimeout = time.Second
	t.Cleanup(func() { tradeEvalTimeout = original })
	server := httptest.NewServer(tradeEvalRouter())
	defer server.Close()
	client := server.Client()
	client.Timeout = 3 * time.Second

	var connections []net.Conn
	defer func() {
		for _, conn := range connections {
			conn.Close()
		}
	}()
	for i := 0; i < cap(tradeEvalSlots); i++ {
		conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		connections = append(connections, conn)
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		// Declare a longer body than we send and leave the socket open.
		if _, err := fmt.Fprintf(conn, "POST /leagues/1/trade-evaluations HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{", server.Listener.Addr()); err != nil {
			t.Fatal(err)
		}
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for len(tradeEvalSlots) != cap(tradeEvalSlots) {
		if time.Now().After(deadline) {
			t.Fatal("slow clients did not occupy all evaluation slots")
		}
		time.Sleep(5 * time.Millisecond)
	}

	post := func() int {
		t.Helper()
		resp, err := client.Post(server.URL+"/leagues/1/trade-evaluations", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	if got := post(); got != http.StatusTooManyRequests {
		t.Fatalf("while all slots are occupied: status = %d, want 429", got)
	}

	// Keep the attacking sockets open beyond the evaluation timeout.
	time.Sleep(tradeEvalTimeout + 200*time.Millisecond)
	if got := post(); got != http.StatusOK {
		t.Fatalf("after evaluation timeout with four stalled clients: status = %d, want 200", got)
	}
	for _, conn := range connections {
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("stalled client status = %d, want 503", resp.StatusCode)
		}
	}
}
