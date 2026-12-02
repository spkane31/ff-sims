// Package nflschedule loads the NFL regular-season schedule automatically.
// ESPN's scoreboard gives each week's games, kickoffs, a flag for times that
// are not set yet, and the teams on bye. nflverse's games file and Sleeper's
// schedule are independent checks: a kickoff is confirmed only when ESPN marks
// its time valid and nflverse has the same matchup at the same time, and byes
// are written only when all three feeds list the same games.
package nflschedule

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // nflverse times are US Eastern; the worker image may lack zoneinfo

	"backend/internal/models"
)

// Game is one matchup as a feed reports it, with Sleeper team codes.
type Game struct {
	// ID is the feed's own game ID.
	ID         string
	Away, Home string
	// Kickoff is in UTC. For ESPN it is meaningful only when TimeValid.
	Kickoff   time.Time
	TimeValid bool
	// Postponed is set for ESPN games marked postponed, suspended or canceled.
	Postponed bool
	// Started is set for ESPN games in progress or final: evidence the game
	// was played at its stored kickoff.
	Started bool
}

// pair is an unordered matchup key, so neutral-site games match whichever
// team each feed calls home.
func (g Game) pair() string {
	if g.Away < g.Home {
		return g.Away + "-" + g.Home
	}
	return g.Home + "-" + g.Away
}

// ESPNWeek is one week of ESPN's scoreboard.
type ESPNWeek struct {
	Games []Game
	Byes  []string
}

// teamAliases maps feed codes to Sleeper's. ESPN uses WSH for Washington;
// nflverse uses LA for the Rams.
var teamAliases = map[string]string{"WSH": "WAS", "LA": "LAR", "JAC": "JAX"}

var knownTeams = func() map[string]bool {
	m := make(map[string]bool, len(models.NFLTeams))
	for _, t := range models.NFLTeams {
		m[t] = true
	}
	return m
}()

// normalizeTeam returns the Sleeper code for a feed's team code.
func normalizeTeam(code string) (string, error) {
	c := strings.ToUpper(strings.TrimSpace(code))
	if a, ok := teamAliases[c]; ok {
		c = a
	}
	if !knownTeams[c] {
		return "", fmt.Errorf("unknown team code %q", code)
	}
	return c, nil
}

// Fetcher reads the three feeds. Base URLs are fields so tests can point
// them at local servers.
type Fetcher struct {
	HTTP        *http.Client
	ESPNBase    string // scoreboard endpoint
	SleeperBase string // e.g. https://api.sleeper.app
	GitHubAPI   string // e.g. https://api.github.com
	GitHubRaw   string // e.g. https://raw.githubusercontent.com
}

// NewFetcher returns a Fetcher for the public feeds.
func NewFetcher() *Fetcher {
	return &Fetcher{
		HTTP:        &http.Client{Timeout: 60 * time.Second},
		ESPNBase:    "https://site.api.espn.com/apis/site/v2/sports/football/nfl/scoreboard",
		SleeperBase: "https://api.sleeper.app",
		GitHubAPI:   "https://api.github.com",
		GitHubRaw:   "https://raw.githubusercontent.com",
	}
}

func (f *Fetcher) get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ff-sims-schedule/1.0")
	resp, err := f.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: status %d", url, resp.StatusCode)
	}
	return resp.Body, nil
}

// ESPNWeek fetches one regular-season week from ESPN's scoreboard.
func (f *Fetcher) ESPNWeek(ctx context.Context, season string, week int) (ESPNWeek, error) {
	body, err := f.get(ctx, fmt.Sprintf("%s?seasontype=2&week=%d&dates=%s&limit=100", f.ESPNBase, week, season))
	if err != nil {
		return ESPNWeek{}, err
	}
	defer body.Close()
	return ParseESPNWeek(body, season, week)
}

type espnScoreboard struct {
	Season struct {
		Year int `json:"year"`
		Type int `json:"type"`
	} `json:"season"`
	Week struct {
		Number     int `json:"number"`
		TeamsOnBye []struct {
			Abbreviation string `json:"abbreviation"`
		} `json:"teamsOnBye"`
	} `json:"week"`
	Events []struct {
		ID     string `json:"id"`
		Date   string `json:"date"`
		Status struct {
			Type struct {
				Name  string `json:"name"`
				State string `json:"state"`
			} `json:"type"`
		} `json:"status"`
		Competitions []struct {
			TimeValid   bool `json:"timeValid"`
			Competitors []struct {
				HomeAway string `json:"homeAway"`
				Team     struct {
					Abbreviation string `json:"abbreviation"`
				} `json:"team"`
			} `json:"competitors"`
		} `json:"competitions"`
	} `json:"events"`
}

// ParseESPNWeek decodes a scoreboard response and checks it is the requested
// regular-season week, since ESPN falls back to the current week when it
// ignores a query parameter.
func ParseESPNWeek(r io.Reader, season string, week int) (ESPNWeek, error) {
	var sb espnScoreboard
	if err := json.NewDecoder(r).Decode(&sb); err != nil {
		return ESPNWeek{}, fmt.Errorf("decode espn scoreboard: %w", err)
	}
	if strconv.Itoa(sb.Season.Year) != season || sb.Season.Type != 2 || sb.Week.Number != week {
		return ESPNWeek{}, fmt.Errorf("espn returned season %d type %d week %d, want %s regular week %d",
			sb.Season.Year, sb.Season.Type, sb.Week.Number, season, week)
	}
	var out ESPNWeek
	for _, b := range sb.Week.TeamsOnBye {
		t, err := normalizeTeam(b.Abbreviation)
		if err != nil {
			return ESPNWeek{}, fmt.Errorf("espn bye: %w", err)
		}
		out.Byes = append(out.Byes, t)
	}
	for _, e := range sb.Events {
		if len(e.Competitions) != 1 {
			return ESPNWeek{}, fmt.Errorf("espn event has %d competitions", len(e.Competitions))
		}
		c := e.Competitions[0]
		g := Game{ID: e.ID, TimeValid: c.TimeValid}
		for _, comp := range c.Competitors {
			t, err := normalizeTeam(comp.Team.Abbreviation)
			if err != nil {
				return ESPNWeek{}, fmt.Errorf("espn game: %w", err)
			}
			switch comp.HomeAway {
			case "home":
				g.Home = t
			case "away":
				g.Away = t
			}
		}
		if g.Home == "" || g.Away == "" {
			return ESPNWeek{}, fmt.Errorf("espn event on %s lacks a home or away team", e.Date)
		}
		kickoff, err := parseESPNTime(e.Date)
		if err != nil {
			return ESPNWeek{}, err
		}
		g.Kickoff = kickoff
		switch e.Status.Type.Name {
		case "STATUS_POSTPONED", "STATUS_CANCELED", "STATUS_SUSPENDED":
			g.Postponed = true
		}
		g.Started = !g.Postponed && (e.Status.Type.State == "in" || e.Status.Type.State == "post")
		out.Games = append(out.Games, g)
	}
	return out, nil
}

// parseESPNTime accepts ESPN's minute-precision dates (2026-12-11T01:15Z)
// as well as full RFC 3339.
func parseESPNTime(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("espn date %q is not RFC 3339", s)
}

// SleeperWeeks fetches Sleeper's regular-season schedule, keyed by week. It
// has matchups and dates but no kickoff times. A bad row fails only its week.
func (f *Fetcher) SleeperWeeks(ctx context.Context, season string) (map[int][]Game, map[int]error, error) {
	body, err := f.get(ctx, fmt.Sprintf("%s/schedule/nfl/regular/%s", f.SleeperBase, season))
	if err != nil {
		return nil, nil, err
	}
	defer body.Close()
	return ParseSleeperSchedule(body)
}

// ParseSleeperSchedule decodes Sleeper's schedule array. A row that can't be
// read is returned as an error for its week, so other weeks still load.
func ParseSleeperSchedule(r io.Reader) (map[int][]Game, map[int]error, error) {
	var rows []struct {
		Week   int    `json:"week"`
		GameID string `json:"game_id"`
		Away   string `json:"away"`
		Home   string `json:"home"`
	}
	if err := json.NewDecoder(r).Decode(&rows); err != nil {
		return nil, nil, fmt.Errorf("decode sleeper schedule: %w", err)
	}
	out := map[int][]Game{}
	weekErrs := map[int]error{}
	for _, row := range rows {
		away, err := normalizeTeam(row.Away)
		if err == nil {
			var home string
			if home, err = normalizeTeam(row.Home); err == nil {
				out[row.Week] = append(out[row.Week], Game{ID: row.GameID, Away: away, Home: home})
				continue
			}
		}
		if weekErrs[row.Week] == nil {
			weekErrs[row.Week] = fmt.Errorf("sleeper: %w", err)
		}
	}
	return out, weekErrs, nil
}

const nflverseRepo = "nflverse/nfldata"
const nflversePath = "data/games.csv"

// NFLverseWeeks resolves the latest commit of nflverse's games file, fetches
// the file at that commit, and returns the season's regular-season games
// keyed by week, errors for weeks with unreadable rows, and the commit SHA.
func (f *Fetcher) NFLverseWeeks(ctx context.Context, season string) (map[int][]Game, map[int]error, string, error) {
	body, err := f.get(ctx, fmt.Sprintf("%s/repos/%s/commits?path=%s&per_page=1", f.GitHubAPI, nflverseRepo, nflversePath))
	if err != nil {
		return nil, nil, "", err
	}
	var commits []struct {
		SHA string `json:"sha"`
	}
	err = json.NewDecoder(body).Decode(&commits)
	body.Close()
	if err != nil {
		return nil, nil, "", fmt.Errorf("decode nflverse commits: %w", err)
	}
	if len(commits) == 0 || commits[0].SHA == "" {
		return nil, nil, "", errors.New("nflverse: no commit found for games file")
	}
	sha := commits[0].SHA
	body, err = f.get(ctx, fmt.Sprintf("%s/%s/%s/%s", f.GitHubRaw, nflverseRepo, sha, nflversePath))
	if err != nil {
		return nil, nil, "", err
	}
	defer body.Close()
	weeks, weekErrs, err := ParseNFLverseGames(body, season)
	return weeks, weekErrs, sha, err
}

var eastern = func() *time.Location {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return loc
}()

// ParseNFLverseGames reads nflverse's games.csv and returns the season's
// regular-season games by week. gameday and gametime are US Eastern. A row
// that can't be read is returned as an error for its week, so other weeks
// still load; a bad header or week number fails the whole file.
func ParseNFLverseGames(r io.Reader, season string) (map[int][]Game, map[int]error, error) {
	cr := csv.NewReader(r)
	cr.ReuseRecord = true
	header, err := cr.Read()
	if err != nil {
		return nil, nil, fmt.Errorf("read nflverse header: %w", err)
	}
	col := map[string]int{}
	for i, h := range header {
		col[h] = i
	}
	for _, need := range []string{"season", "game_type", "week", "gameday", "gametime", "away_team", "home_team"} {
		if _, ok := col[need]; !ok {
			return nil, nil, fmt.Errorf("nflverse header lacks %q", need)
		}
	}
	out := map[int][]Game{}
	weekErrs := map[int]error{}
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read nflverse: %w", err)
		}
		id := ""
		if i, ok := col["game_id"]; ok {
			id = rec[i]
		}
		if rec[col["season"]] != season || rec[col["game_type"]] != "REG" {
			continue
		}
		week, err := strconv.Atoi(rec[col["week"]])
		if err != nil {
			return nil, nil, fmt.Errorf("nflverse week %q: %w", rec[col["week"]], err)
		}
		g, err := nflverseGame(rec, col, id)
		if err != nil {
			if weekErrs[week] == nil {
				weekErrs[week] = err
			}
			continue
		}
		out[week] = append(out[week], g)
	}
	return out, weekErrs, nil
}

func nflverseGame(rec []string, col map[string]int, id string) (Game, error) {
	away, err := normalizeTeam(rec[col["away_team"]])
	if err != nil {
		return Game{}, fmt.Errorf("nflverse: %w", err)
	}
	home, err := normalizeTeam(rec[col["home_team"]])
	if err != nil {
		return Game{}, fmt.Errorf("nflverse: %w", err)
	}
	kickoff, err := time.ParseInLocation("2006-01-02 15:04", rec[col["gameday"]]+" "+rec[col["gametime"]], eastern)
	if err != nil {
		return Game{}, fmt.Errorf("nflverse %s at %s: kickoff %q %q: %w", away, home, rec[col["gameday"]], rec[col["gametime"]], err)
	}
	return Game{ID: id, Away: away, Home: home, Kickoff: kickoff.UTC(), TimeValid: true}, nil
}
