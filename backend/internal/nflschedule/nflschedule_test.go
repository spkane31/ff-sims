package nflschedule_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"backend/internal/kickoffs"
	"backend/internal/models"
	"backend/internal/nflschedule"
)

func openDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.NFLKickoff{}, &models.NFLTeamBye{}, &models.NFLScheduleRevision{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type feeds struct {
	espn     map[int]nflschedule.ESPNWeek
	nflverse map[int][]nflschedule.Game
	sleeper  map[int][]nflschedule.Game
}

// loadFeeds parses the trimmed public feeds in testdata (fetched 2026-12-01).
func loadFeeds(t *testing.T) feeds {
	t.Helper()
	f := feeds{espn: map[int]nflschedule.ESPNWeek{}}
	for _, w := range []int{13, 14, 18} {
		e, err := nflschedule.ParseESPNWeek(strings.NewReader(readFile(t, "espn_week"+strconv.Itoa(w)+".json")), "2026", w)
		if err != nil {
			t.Fatalf("espn week %d: %v", w, err)
		}
		f.espn[w] = e
	}
	var err error
	var weekErrs map[int]error
	if f.nflverse, weekErrs, err = nflschedule.ParseNFLverseGames(strings.NewReader(readFile(t, "nflverse_games.csv")), "2026"); err != nil || len(weekErrs) > 0 {
		t.Fatal(err, weekErrs)
	}
	if f.sleeper, weekErrs, err = nflschedule.ParseSleeperSchedule(strings.NewReader(readFile(t, "sleeper_2026.json"))); err != nil || len(weekErrs) > 0 {
		t.Fatal(err, weekErrs)
	}
	return f
}

func (f feeds) reconcile(t *testing.T, week int) nflschedule.Week {
	t.Helper()
	w, err := nflschedule.Reconcile("2026", week, f.espn[week], f.nflverse[week], f.sleeper[week])
	if err != nil {
		t.Fatalf("reconcile week %d: %v", week, err)
	}
	return w
}

func storedWeek(t *testing.T, db *gorm.DB, week int) kickoffs.Schedule {
	t.Helper()
	var s kickoffs.Schedule
	db.Where("season = '2026' AND week = ?", week).Order("team").Find(&s.Kickoffs)
	db.Where("season = '2026' AND week = ?", week).Order("team").Find(&s.Byes)
	return s
}

func byeTeams(s kickoffs.Schedule) []string {
	var out []string
	for _, b := range s.Byes {
		out = append(out, b.Team)
	}
	slices.Sort(out)
	return out
}

func kickoffFor(t *testing.T, s kickoffs.Schedule, team string) models.NFLKickoff {
	t.Helper()
	for _, k := range s.Kickoffs {
		if k.Team == team {
			return k
		}
	}
	t.Fatalf("no kickoff for %s", team)
	return models.NFLKickoff{}
}

var beforeWeek13 = time.Date(2026, 12, 2, 4, 0, 0, 0, time.UTC)

func TestWeek14LoadsConfirmedWithByes(t *testing.T) {
	f := loadFeeds(t)
	db := openDB(t)
	res, err := nflschedule.Apply(db, f.reconcile(t, 14), "sha1", beforeWeek13)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Revisions != 32 || len(res.Unconfirmed) != 0 {
		t.Fatalf("result %+v", res)
	}
	s := storedWeek(t, db, 14)
	if len(s.Kickoffs) != 30 || !slices.Equal(byeTeams(s), []string{"ARI", "DAL"}) {
		t.Fatalf("got %d kickoff rows, byes %v", len(s.Kickoffs), byeTeams(s))
	}
	if missing := s.Unconfirmed()[kickoffs.Week{Season: "2026", Week: 14}]; len(missing) != 0 {
		t.Fatalf("unconfirmed %v", missing)
	}
	// Washington is WSH on ESPN; Thursday night is 8:15 PM EST.
	was := kickoffFor(t, s, "WAS")
	if was.Opponent != "HOU" || !was.Verified || was.Source != nflschedule.Source {
		t.Errorf("WAS row %+v", was)
	}
	min := kickoffFor(t, s, "MIN")
	if !min.KickoffAt.Equal(time.Date(2026, 12, 11, 1, 15, 0, 0, time.UTC)) {
		t.Errorf("MIN kickoff %v", min.KickoffAt)
	}
}

func TestLoadsBeforeHistoryMigration(t *testing.T) {
	f := loadFeeds(t)
	db := openDB(t)
	if err := db.Migrator().DropTable(&models.NFLScheduleRevision{}); err != nil {
		t.Fatal(err)
	}
	res, err := nflschedule.Apply(db, f.reconcile(t, 14), "sha1", beforeWeek13)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || !res.NoHistory || res.Revisions != 0 {
		t.Fatalf("result %+v", res)
	}
	if missing := storedWeek(t, db, 14).Unconfirmed()[kickoffs.Week{Season: "2026", Week: 14}]; len(missing) != 0 {
		t.Fatalf("unconfirmed %v", missing)
	}
}

func TestWeek13Byes(t *testing.T) {
	w := loadFeeds(t).reconcile(t, 13)
	var byes []string
	for _, b := range w.Byes {
		byes = append(byes, b.Team)
	}
	if !slices.Equal(byes, []string{"BAL", "IND", "LV", "NYJ"}) || len(w.Kickoffs) != 28 || len(w.Unconfirmed) != 0 {
		t.Fatalf("byes %v, %d rows, unconfirmed %v", byes, len(w.Kickoffs), w.Unconfirmed)
	}
	// nflverse's LA is the Rams.
	for _, k := range w.Kickoffs {
		if k.Team == "KC" && k.Opponent != "LAR" {
			t.Errorf("KC opponent %s", k.Opponent)
		}
	}
}

func TestWeek18TBDConfirmsNothing(t *testing.T) {
	f := loadFeeds(t)
	w := f.reconcile(t, 18)
	if len(w.Kickoffs) != 32 || len(w.Byes) != 0 || len(w.Unconfirmed) != 16 || len(w.Disagreements) != 0 {
		t.Fatalf("rows %d byes %d unconfirmed %d disagreements %v", len(w.Kickoffs), len(w.Byes), len(w.Unconfirmed), w.Disagreements)
	}
	for _, k := range w.Kickoffs {
		// ESPN's placeholder is ignored; nflverse's 13:00 ET candidate is kept.
		if k.Verified || !k.KickoffAt.Equal(time.Date(2027, 1, 10, 18, 0, 0, 0, time.UTC)) {
			t.Fatalf("row %+v", k)
		}
	}
}

func TestWeek18ConfirmedOnceTimesAreSet(t *testing.T) {
	f := loadFeeds(t)
	db := openDB(t)
	if _, err := nflschedule.Apply(db, f.reconcile(t, 18), "sha1", beforeWeek13); err != nil {
		t.Fatal(err)
	}
	// The NFL announces BUF-NYJ for 4:25 PM ET and both feeds update.
	set := time.Date(2027, 1, 10, 21, 25, 0, 0, time.UTC)
	espn := f.espn[18]
	espn.Games = slices.Clone(espn.Games)
	for i, g := range espn.Games {
		if g.Home == "BUF" {
			espn.Games[i].Kickoff, espn.Games[i].TimeValid = set, true
		}
	}
	nv := slices.Clone(f.nflverse[18])
	for i, g := range nv {
		if g.Home == "BUF" {
			nv[i].Kickoff = set
		}
	}
	w, err := nflschedule.Reconcile("2026", 18, espn, nv, f.sleeper[18])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nflschedule.Apply(db, w, "sha2", beforeWeek13.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	s := storedWeek(t, db, 18)
	if buf := kickoffFor(t, s, "BUF"); !buf.Verified || !buf.KickoffAt.Equal(set) {
		t.Errorf("BUF %+v", buf)
	}
	if kickoffFor(t, s, "KC").Verified {
		t.Error("KC confirmed without a set time")
	}
}

func TestDisagreementLeavesGameUnconfirmed(t *testing.T) {
	f := loadFeeds(t)
	nv := slices.Clone(f.nflverse[14])
	for i, g := range nv {
		if g.Home == "SEA" {
			nv[i].Kickoff = nv[i].Kickoff.Add(-3*time.Hour - 25*time.Minute)
		}
	}
	w, err := nflschedule.Reconcile("2026", 14, f.espn[14], nv, f.sleeper[14])
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Disagreements) != 1 || !strings.Contains(w.Disagreements[0], "NYG at SEA") {
		t.Fatalf("disagreements %v", w.Disagreements)
	}
	db := openDB(t)
	if _, err := nflschedule.Apply(db, w, "sha1", beforeWeek13); err != nil {
		t.Fatal(err)
	}
	s := storedWeek(t, db, 14)
	if kickoffFor(t, s, "SEA").Verified || kickoffFor(t, s, "NYG").Verified || !kickoffFor(t, s, "GB").Verified {
		t.Fatal("only NYG-SEA should be unconfirmed")
	}
	var rev models.NFLScheduleRevision
	db.Where("team = 'SEA'").Last(&rev)
	if rev.ESPNKickoffAt == nil || rev.NFLverseKickoffAt == nil || rev.ESPNKickoffAt.Equal(*rev.NFLverseKickoffAt) {
		t.Errorf("revision should keep both feeds' times: %+v", rev)
	}
	if rev.ESPNGameID == "" || rev.NFLverseGameID != "2026_14_NYG_SEA" || rev.SleeperGameID == "" {
		t.Errorf("revision should keep each feed's game ID: %+v", rev)
	}
}

func TestUnconfirmedNeverReplacesConfirmed(t *testing.T) {
	f := loadFeeds(t)
	db := openDB(t)
	if _, err := nflschedule.Apply(db, f.reconcile(t, 14), "sha1", beforeWeek13); err != nil {
		t.Fatal(err)
	}
	espn := f.espn[14]
	espn.Games = slices.Clone(espn.Games)
	for i, g := range espn.Games {
		if g.Home == "SEA" {
			espn.Games[i].Kickoff = g.Kickoff.Add(4 * time.Hour)
		}
	}
	w, err := nflschedule.Reconcile("2026", 14, espn, f.nflverse[14], f.sleeper[14])
	if err != nil {
		t.Fatal(err)
	}
	res, err := nflschedule.Apply(db, w, "sha2", beforeWeek13.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Kept) != 1 || len(res.Disagreements) != 1 {
		t.Fatalf("result %+v", res)
	}
	sea := kickoffFor(t, storedWeek(t, db, 14), "SEA")
	if !sea.Verified || !sea.KickoffAt.Equal(time.Date(2026, 12, 13, 21, 25, 0, 0, time.UTC)) {
		t.Errorf("SEA %+v", sea)
	}
}

func TestFlexMovesKickoffAndAsOfKeepsHistory(t *testing.T) {
	f := loadFeeds(t)
	db := openDB(t)
	t0 := beforeWeek13
	if _, err := nflschedule.Apply(db, f.reconcile(t, 14), "sha1", t0); err != nil {
		t.Fatal(err)
	}
	// TEN at DET flexed from 1:00 to 4:25 PM ET, in both feeds.
	flexed := time.Date(2026, 12, 13, 21, 25, 0, 0, time.UTC)
	espn := f.espn[14]
	espn.Games = slices.Clone(espn.Games)
	for i, g := range espn.Games {
		if g.Home == "DET" {
			espn.Games[i].Kickoff = flexed
		}
	}
	nv := slices.Clone(f.nflverse[14])
	for i, g := range nv {
		if g.Home == "DET" {
			nv[i].Kickoff = flexed
		}
	}
	w, err := nflschedule.Reconcile("2026", 14, espn, nv, f.sleeper[14])
	if err != nil {
		t.Fatal(err)
	}
	t1 := t0.Add(48 * time.Hour)
	res, err := nflschedule.Apply(db, w, "sha2", t1)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Revisions != 2 {
		t.Fatalf("result %+v", res)
	}
	if det := kickoffFor(t, storedWeek(t, db, 14), "DET"); !det.KickoffAt.Equal(flexed) || !det.Verified {
		t.Errorf("DET %+v", det)
	}
	before, err := nflschedule.AsOf(db, "2026", 14, t1.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if det := kickoffFor(t, before, "DET"); !det.KickoffAt.Equal(time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)) {
		t.Errorf("as of before the flex: %v", det.KickoffAt)
	}
	after, err := nflschedule.AsOf(db, "2026", 14, t1)
	if err != nil {
		t.Fatal(err)
	}
	if det := kickoffFor(t, after, "DET"); !det.KickoffAt.Equal(flexed) {
		t.Errorf("as of the flex: %v", det.KickoffAt)
	}
	if missing := after.Unconfirmed()[kickoffs.Week{Season: "2026", Week: 14}]; len(missing) != 0 {
		t.Errorf("as-of week incomplete: %v", missing)
	}
	if early, _ := nflschedule.AsOf(db, "2026", 14, t0.Add(-time.Second)); len(early.Kickoffs)+len(early.Byes) != 0 {
		t.Errorf("nothing was known before the first load: %+v", early)
	}
}

func TestKickedOffGameIsLeftAlone(t *testing.T) {
	f := loadFeeds(t)
	db := openDB(t)
	if _, err := nflschedule.Apply(db, f.reconcile(t, 14), "sha1", beforeWeek13); err != nil {
		t.Fatal(err)
	}
	// During Thursday's game (ESPN shows it in progress), both feeds show
	// MIN at NE an hour later.
	espn := f.espn[14]
	espn.Games = slices.Clone(espn.Games)
	for i, g := range espn.Games {
		if g.Home == "NE" {
			espn.Games[i].Kickoff = g.Kickoff.Add(time.Hour)
			espn.Games[i].Started = true
		}
	}
	nv := slices.Clone(f.nflverse[14])
	for i, g := range nv {
		if g.Home == "NE" {
			nv[i].Kickoff = nv[i].Kickoff.Add(time.Hour)
		}
	}
	w, err := nflschedule.Reconcile("2026", 14, espn, nv, f.sleeper[14])
	if err != nil {
		t.Fatal(err)
	}
	res, err := nflschedule.Apply(db, w, "sha2", time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Kept) != 1 || !strings.Contains(res.Kept[0], "started") {
		t.Fatalf("kept %v", res.Kept)
	}
	if ne := kickoffFor(t, storedWeek(t, db, 14), "NE"); !ne.KickoffAt.Equal(time.Date(2026, 12, 11, 1, 15, 0, 0, time.UTC)) {
		t.Errorf("NE moved to %v", ne.KickoffAt)
	}
}

func TestCompleteWeekNotReplacedByIncomplete(t *testing.T) {
	f := loadFeeds(t)
	db := openDB(t)
	if _, err := nflschedule.Apply(db, f.reconcile(t, 14), "sha1", beforeWeek13); err != nil {
		t.Fatal(err)
	}
	// A new matchup the feeds can't agree a time on: swap opponents for two
	// games so no confirmed row can be kept.
	w := f.reconcile(t, 14)
	for i := range w.Kickoffs {
		k := &w.Kickoffs[i]
		k.Verified = false
		switch k.Team {
		case "SEA":
			k.Opponent = "SF"
		case "SF":
			k.Opponent = "SEA"
		case "NYG":
			k.Opponent = "LAR"
		case "LAR":
			k.Opponent = "NYG"
		}
	}
	res, err := nflschedule.Apply(db, w, "sha2", beforeWeek13.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped == "" || res.Changed {
		t.Fatalf("result %+v", res)
	}
	if sea := kickoffFor(t, storedWeek(t, db, 14), "SEA"); sea.Opponent != "NYG" || !sea.Verified {
		t.Errorf("SEA %+v", sea)
	}
}

func TestUnchangedRefreshAddsNoRevisions(t *testing.T) {
	f := loadFeeds(t)
	db := openDB(t)
	if _, err := nflschedule.Apply(db, f.reconcile(t, 14), "sha1", beforeWeek13); err != nil {
		t.Fatal(err)
	}
	res, err := nflschedule.Apply(db, f.reconcile(t, 14), "sha2", beforeWeek13.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var n int64
	db.Model(&models.NFLScheduleRevision{}).Count(&n)
	if res.Changed || res.Revisions != 0 || n != 32 {
		t.Fatalf("result %+v, %d revisions", res, n)
	}
}

func TestHandLoadedWeekIsKept(t *testing.T) {
	f := loadFeeds(t)
	db := openDB(t)
	w := f.reconcile(t, 13)
	for i := range w.Kickoffs {
		w.Kickoffs[i].Source = "nfl.com"
	}
	if err := kickoffs.Replace(db, kickoffs.Schedule{Kickoffs: w.Kickoffs, Byes: w.Byes}); err != nil {
		t.Fatal(err)
	}
	res, err := nflschedule.Apply(db, f.reconcile(t, 13), "sha1", beforeWeek13)
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Fatalf("identical week rewritten: %+v", res)
	}
	if k := kickoffFor(t, storedWeek(t, db, 13), "KC"); k.Source != "nfl.com" {
		t.Errorf("KC source %q", k.Source)
	}
}

func TestReconcileRejects(t *testing.T) {
	f := loadFeeds(t)
	dropFirst := func(g []nflschedule.Game) []nflschedule.Game { return slices.Clone(g[1:]) }
	cases := map[string]func() error{
		"game missing from espn": func() error {
			e := f.espn[14]
			e.Games = dropFirst(e.Games)
			_, err := nflschedule.Reconcile("2026", 14, e, f.nflverse[14], f.sleeper[14])
			return err
		},
		"game missing from nflverse": func() error {
			_, err := nflschedule.Reconcile("2026", 14, f.espn[14], dropFirst(f.nflverse[14]), f.sleeper[14])
			return err
		},
		"game missing from sleeper": func() error {
			_, err := nflschedule.Reconcile("2026", 14, f.espn[14], f.nflverse[14], dropFirst(f.sleeper[14]))
			return err
		},
		"team with no game or bye": func() error {
			e := f.espn[14]
			e.Byes = e.Byes[:1]
			_, err := nflschedule.Reconcile("2026", 14, e, f.nflverse[14], f.sleeper[14])
			return err
		},
		"team listed twice": func() error {
			e := f.espn[14]
			e.Byes = append(slices.Clone(e.Byes), "SEA")
			_, err := nflschedule.Reconcile("2026", 14, e, f.nflverse[14], f.sleeper[14])
			return err
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			if err := run(); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestParseRejects(t *testing.T) {
	if _, err := nflschedule.ParseESPNWeek(strings.NewReader(readFile(t, "espn_week14.json")), "2026", 15); err == nil {
		t.Error("espn returning another week must be rejected")
	}
	bad := strings.Replace(readFile(t, "espn_week14.json"), `"WSH"`, `"XXX"`, 1)
	if _, err := nflschedule.ParseESPNWeek(strings.NewReader(bad), "2026", 14); err == nil {
		t.Error("unknown espn team code must be rejected")
	}
	csv := "season,game_type,week,gameday,gametime,away_team,home_team\n2026,REG,14,2026-12-13,13:00,ZZZ,DET\n"
	if _, weekErrs, err := nflschedule.ParseNFLverseGames(strings.NewReader(csv), "2026"); err != nil || weekErrs[14] == nil {
		t.Errorf("unknown nflverse team code must fail week 14: %v %v", err, weekErrs)
	}
}

func TestNFLverseTimesAreEastern(t *testing.T) {
	csv := "season,game_type,week,gameday,gametime,away_team,home_team\n" +
		"2026,REG,14,2026-12-13,13:00,TEN,DET\n2026,REG,18,2027-01-10,20:20,SEA,LA\n2026,PRE,1,2026-08-10,19:00,SEA,LA\n"
	weeks, _, err := nflschedule.ParseNFLverseGames(strings.NewReader(csv), "2026")
	if err != nil {
		t.Fatal(err)
	}
	if got := weeks[14][0].Kickoff; !got.Equal(time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)) {
		t.Errorf("week 14 %v", got)
	}
	if got := weeks[18][0]; got.Home != "LAR" || !got.Kickoff.Equal(time.Date(2027, 1, 11, 1, 20, 0, 0, time.UTC)) {
		t.Errorf("week 18 %+v", got)
	}
	if len(weeks[1]) != 0 {
		t.Error("preseason games must be skipped")
	}
}

// TestRefreshFromFeeds runs a whole refresh against local copies of the feeds.
// Week 13 is the current week, 14 loads confirmed, 18 loads unconfirmed, and
// the weeks in between, absent from the fixtures, are reported as failed.
func TestRefreshFromFeeds(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/espn", func(w http.ResponseWriter, r *http.Request) {
		name := "espn_week" + r.URL.Query().Get("week") + ".json"
		if _, err := os.Stat("testdata/" + name); err != nil || r.URL.Query().Get("dates") != "2026" || r.URL.Query().Get("seasontype") != "2" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(readFile(t, name)))
	})
	mux.HandleFunc("/schedule/nfl/regular/2026", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(readFile(t, "sleeper_2026.json")))
	})
	mux.HandleFunc("/repos/nflverse/nfldata/commits", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"sha":"abc123"}]`))
	})
	mux.HandleFunc("/nflverse/nfldata/abc123/data/games.csv", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(readFile(t, "nflverse_games.csv")))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	f := &nflschedule.Fetcher{HTTP: srv.Client(), ESPNBase: srv.URL + "/espn", SleeperBase: srv.URL, GitHubAPI: srv.URL, GitHubRaw: srv.URL}

	db := openDB(t)
	rep, err := nflschedule.Refresh(context.Background(), db, f, "2026", 13, func() time.Time { return beforeWeek13 })
	if err != nil {
		t.Fatal(err)
	}
	if rep.NFLverseSHA != "abc123" || len(rep.Weeks) != 3 || len(rep.FailedWeeks) != 3 || len(rep.Disagreements()) != 0 {
		t.Fatalf("report %+v", rep)
	}
	for _, w := range []int{13, 14} {
		if missing := storedWeek(t, db, w).Unconfirmed()[kickoffs.Week{Season: "2026", Week: w}]; len(missing) != 0 {
			t.Errorf("week %d unconfirmed %v", w, missing)
		}
	}
	var rev models.NFLScheduleRevision
	db.Where("week = 14").First(&rev)
	if rev.NFLverseSHA != "abc123" {
		t.Errorf("revision sha %q", rev.NFLverseSHA)
	}
}

// feedServer serves the testdata feeds, with optional edits to the nflverse
// and Sleeper files.
func feedServer(t *testing.T, editNFLverse, editSleeper func(string) string) *nflschedule.Fetcher {
	t.Helper()
	if editNFLverse == nil {
		editNFLverse = func(s string) string { return s }
	}
	if editSleeper == nil {
		editSleeper = func(s string) string { return s }
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/espn", func(w http.ResponseWriter, r *http.Request) {
		name := "espn_week" + r.URL.Query().Get("week") + ".json"
		if _, err := os.Stat("testdata/" + name); err != nil {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(readFile(t, name)))
	})
	mux.HandleFunc("/schedule/nfl/regular/2026", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(editSleeper(readFile(t, "sleeper_2026.json"))))
	})
	mux.HandleFunc("/repos/nflverse/nfldata/commits", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"sha":"abc123"}]`))
	})
	mux.HandleFunc("/nflverse/nfldata/abc123/data/games.csv", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(editNFLverse(readFile(t, "nflverse_games.csv"))))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &nflschedule.Fetcher{HTTP: srv.Client(), ESPNBase: srv.URL + "/espn", SleeperBase: srv.URL, GitHubAPI: srv.URL, GitHubRaw: srv.URL}
}

// A bad row in one week must not stop other weeks from loading.
func TestBadFeedRowFailsOnlyItsWeek(t *testing.T) {
	for name, f := range map[string]*nflschedule.Fetcher{
		"blank nflverse week 18 time": feedServer(t, func(s string) string {
			return strings.Replace(s, "2027-01-10,Sunday,13:00,NYJ", "2027-01-10,Sunday,,NYJ", 1)
		}, nil),
		"unknown sleeper week 18 team": feedServer(t, nil, func(s string) string {
			i := strings.Index(s, `"week": 18`)
			return s[:i] + strings.Replace(s[i:], `"away": "NYJ"`, `"away": "XXX"`, 1)
		}),
	} {
		t.Run(name, func(t *testing.T) {
			db := openDB(t)
			rep, err := refreshAt(db, f, beforeWeek13)
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.FailedWeeks) == 0 || !slices.ContainsFunc(rep.FailedWeeks, func(s string) bool { return strings.HasPrefix(s, "18:") }) {
				t.Fatalf("week 18 should fail: %v", rep.FailedWeeks)
			}
			if s := storedWeek(t, db, 14); len(s.Kickoffs) != 30 {
				t.Fatalf("week 14 has %d kickoff rows", len(s.Kickoffs))
			}
		})
	}
}

// A postponed game must stop triggering captures at its old time, and take
// its new time once both feeds agree, even after the old time has passed.
func TestPostponedGameLosesOldWindowAndTakesNewTime(t *testing.T) {
	f := loadFeeds(t)
	db := openDB(t)
	if _, err := nflschedule.Apply(db, f.reconcile(t, 14), "sha1", beforeWeek13); err != nil {
		t.Fatal(err)
	}
	oldKickoff := time.Date(2026, 12, 11, 1, 15, 0, 0, time.UTC)

	espn := f.espn[14]
	espn.Games = slices.Clone(espn.Games)
	for i, g := range espn.Games {
		if g.Home == "NE" {
			espn.Games[i].Postponed = true
		}
	}
	w, err := nflschedule.Reconcile("2026", 14, espn, f.nflverse[14], f.sleeper[14])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nflschedule.Apply(db, w, "sha2", oldKickoff.Add(-3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if ne := kickoffFor(t, storedWeek(t, db, 14), "NE"); ne.Verified {
		t.Fatalf("postponed game still confirmed: %+v", ne)
	}

	// Rescheduled to Saturday 1:00 PM ET; both feeds agree, ESPN shows it scheduled.
	newKickoff := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	espn.Games = slices.Clone(f.espn[14].Games)
	for i, g := range espn.Games {
		if g.Home == "NE" {
			espn.Games[i].Kickoff = newKickoff
		}
	}
	nv := slices.Clone(f.nflverse[14])
	for i, g := range nv {
		if g.Home == "NE" {
			nv[i].Kickoff = newKickoff
		}
	}
	w, err = nflschedule.Reconcile("2026", 14, espn, nv, f.sleeper[14])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nflschedule.Apply(db, w, "sha3", oldKickoff.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if ne := kickoffFor(t, storedWeek(t, db, 14), "NE"); !ne.Verified || !ne.KickoffAt.Equal(newKickoff) {
		t.Fatalf("rescheduled game %+v", ne)
	}
}

// History must match the live row when a hand-loaded week is unchanged.
func TestUnchangedHandLoadedRowKeepsSourceInHistory(t *testing.T) {
	f := loadFeeds(t)
	db := openDB(t)
	w := f.reconcile(t, 13)
	for i := range w.Kickoffs {
		w.Kickoffs[i].Source = "nfl.com"
	}
	if err := kickoffs.Replace(db, kickoffs.Schedule{Kickoffs: w.Kickoffs, Byes: w.Byes}); err != nil {
		t.Fatal(err)
	}
	if _, err := nflschedule.Apply(db, f.reconcile(t, 13), "sha1", beforeWeek13); err != nil {
		t.Fatal(err)
	}
	asOf, err := nflschedule.AsOf(db, "2026", 13, beforeWeek13)
	if err != nil {
		t.Fatal(err)
	}
	if k := kickoffFor(t, asOf, "KC"); k.Source != "nfl.com" {
		t.Errorf("history says %q, live row says nfl.com", k.Source)
	}
}

func refreshAt(db *gorm.DB, f *nflschedule.Fetcher, now time.Time) (nflschedule.Report, error) {
	return nflschedule.Refresh(context.Background(), db, f, "2026", 13, func() time.Time { return now })
}

// History must not claim a schedule was known before the feeds behind it
// were read: a revision takes effect after ESPN's response arrived.
func TestRevisionTakesEffectAfterFeedsAreRead(t *testing.T) {
	var served time.Time
	f := feedServer(t, nil, nil)
	inner := f.HTTP.Transport
	if inner == nil {
		inner = http.DefaultTransport
	}
	f.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp, err := inner.RoundTrip(r)
		if strings.Contains(r.URL.Path, "/espn") && r.URL.Query().Get("week") == "14" {
			time.Sleep(20 * time.Millisecond)
			served = time.Now()
		}
		return resp, err
	})
	db := openDB(t)
	if _, err := nflschedule.Refresh(context.Background(), db, f, "2026", 13, time.Now); err != nil {
		t.Fatal(err)
	}
	var rev models.NFLScheduleRevision
	if err := db.Where("week = 14").First(&rev).Error; err != nil {
		t.Fatal(err)
	}
	if rev.ObservedAt.Before(served) {
		t.Errorf("week 14 observed at %v, before ESPN served it at %v", rev.ObservedAt, served)
	}
	if rev.FeedsReadAt == nil || rev.FeedsReadAt.After(rev.ObservedAt) {
		t.Errorf("feeds read at %v, observed at %v", rev.FeedsReadAt, rev.ObservedAt)
	}
	if early, _ := nflschedule.AsOf(db, "2026", 14, served.Add(-time.Millisecond)); len(early.Kickoffs) != 0 {
		t.Errorf("as of before ESPN answered, history has %d kickoff rows", len(early.Kickoffs))
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A refresh whose feeds were read before those of an already-applied result
// must not overwrite it.
func TestOlderFeedReadDoesNotOverwriteNewer(t *testing.T) {
	f := loadFeeds(t)
	db := openDB(t)
	older, newer := beforeWeek13, beforeWeek13.Add(time.Minute)

	// The newer run sees DET flexed to 4:25 PM ET and applies first.
	flexed := time.Date(2026, 12, 13, 21, 25, 0, 0, time.UTC)
	espn := f.espn[14]
	espn.Games = slices.Clone(espn.Games)
	for i, g := range espn.Games {
		if g.Home == "DET" {
			espn.Games[i].Kickoff = flexed
		}
	}
	nv := slices.Clone(f.nflverse[14])
	for i, g := range nv {
		if g.Home == "DET" {
			nv[i].Kickoff = flexed
		}
	}
	wNew, err := nflschedule.Reconcile("2026", 14, espn, nv, f.sleeper[14])
	if err != nil {
		t.Fatal(err)
	}
	wNew.FeedsReadAt = newer
	if _, err := nflschedule.Apply(db, wNew, "sha2", newer.Add(time.Second)); err != nil {
		t.Fatal(err)
	}

	// The older run, still holding the pre-flex time, commits last.
	wOld := f.reconcile(t, 14)
	wOld.FeedsReadAt = older
	res, err := nflschedule.Apply(db, wOld, "sha1", newer.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped == "" || res.Changed {
		t.Fatalf("stale result applied: %+v", res)
	}
	if det := kickoffFor(t, storedWeek(t, db, 14), "DET"); !det.KickoffAt.Equal(flexed) {
		t.Errorf("DET reverted to %v", det.KickoffAt)
	}
	asOf, err := nflschedule.AsOf(db, "2026", 14, newer.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if det := kickoffFor(t, asOf, "DET"); !det.KickoffAt.Equal(flexed) {
		t.Errorf("history says DET at %v", det.KickoffAt)
	}
}

// A confirmed game whose kickoff passed without ESPN ever showing it started
// (postponed between refreshes) takes its new time once both feeds agree.
func TestPassedKickoffWithoutStartTakesNewTime(t *testing.T) {
	f := loadFeeds(t)
	db := openDB(t)
	if _, err := nflschedule.Apply(db, f.reconcile(t, 14), "sha1", beforeWeek13); err != nil {
		t.Fatal(err)
	}
	newKickoff := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	espn := f.espn[14]
	espn.Games = slices.Clone(espn.Games)
	for i, g := range espn.Games {
		if g.Home == "NE" {
			espn.Games[i].Kickoff = newKickoff
		}
	}
	nv := slices.Clone(f.nflverse[14])
	for i, g := range nv {
		if g.Home == "NE" {
			nv[i].Kickoff = newKickoff
		}
	}
	w, err := nflschedule.Reconcile("2026", 14, espn, nv, f.sleeper[14])
	if err != nil {
		t.Fatal(err)
	}
	afterOldKickoff := time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)
	res, err := nflschedule.Apply(db, w, "sha2", afterOldKickoff)
	if err != nil {
		t.Fatal(err)
	}
	if ne := kickoffFor(t, storedWeek(t, db, 14), "NE"); !ne.Verified || !ne.KickoffAt.Equal(newKickoff) {
		t.Fatalf("NE %+v, kept %v", ne, res.Kept)
	}
}

func TestESPNGameState(t *testing.T) {
	in := readFile(t, "espn_week14.json")
	in = strings.Replace(in, `"name": "STATUS_SCHEDULED"`, `"name": "STATUS_IN_PROGRESS", "state": "in"`, 1)
	in = strings.Replace(in, `"name": "STATUS_SCHEDULED"`, `"name": "STATUS_POSTPONED", "state": "post"`, 1)
	w, err := nflschedule.ParseESPNWeek(strings.NewReader(in), "2026", 14)
	if err != nil {
		t.Fatal(err)
	}
	if g := w.Games[0]; !g.Started || g.Postponed {
		t.Errorf("in-progress game %+v", g)
	}
	if g := w.Games[1]; g.Started || !g.Postponed {
		t.Errorf("postponed game %+v", g)
	}
	if g := w.Games[2]; g.Started || g.Postponed {
		t.Errorf("scheduled game %+v", g)
	}
}
