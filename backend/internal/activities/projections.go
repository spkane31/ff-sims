package activities

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"backend/internal/models"
	"backend/internal/sleeper"
)

const projectionSource = "sleeper"

// PregameCaptureLead is how far before a kickoff window the pregame capture
// runs. A capture counts toward a window only within PregameCaptureMaxAge of
// its kickoff.
const (
	PregameCaptureLead   = 60 * time.Minute
	PregameCaptureMaxAge = 2 * time.Hour
)

// ProjectionActivities captures Sleeper weekly projections and reports on
// pregame window coverage.
type ProjectionActivities struct {
	DB      *gorm.DB
	Sleeper *sleeper.Client
	// Companies are the projection providers expected in every response;
	// a response missing one is reported, not failed.
	Companies []string
	// RetentionDays bounds how long captures that are not replay-eligible
	// are kept. Zero keeps them forever.
	RetentionDays int
	// Now overrides the clock in tests.
	Now func() time.Time
}

// NewProjectionActivitiesFromEnv reads SLEEPER_PROJECTION_COMPANIES
// (comma-separated, default "rotowire") and PROJECTION_RETENTION_DAYS
// (default 90, 0 disables pruning).
func NewProjectionActivitiesFromEnv(db *gorm.DB, sc *sleeper.Client) (*ProjectionActivities, error) {
	companies := []string{"rotowire"}
	if v := strings.TrimSpace(os.Getenv("SLEEPER_PROJECTION_COMPANIES")); v != "" {
		companies = nil
		for _, c := range strings.Split(v, ",") {
			if c = strings.TrimSpace(c); c != "" {
				companies = append(companies, c)
			}
		}
	}
	retention := 90
	if v := strings.TrimSpace(os.Getenv("PROJECTION_RETENTION_DAYS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("PROJECTION_RETENTION_DAYS must be a non-negative integer, got %q", v)
		}
		retention = n
	}
	if len(companies) == 0 {
		return nil, errors.New("SLEEPER_PROJECTION_COMPANIES must name at least one company")
	}
	return &ProjectionActivities{DB: db, Sleeper: sc, Companies: companies, RetentionDays: retention}, nil
}

func (a *ProjectionActivities) now() time.Time {
	if a.Now != nil {
		return a.Now().UTC()
	}
	return time.Now().UTC()
}

// GetProjectionNFLState returns Sleeper's current NFL state.
func (a *ProjectionActivities) GetProjectionNFLState(ctx context.Context) (sleeper.NFLState, error) {
	s, err := a.Sleeper.GetNFLState(ctx)
	if err != nil {
		return sleeper.NFLState{}, fmt.Errorf("get nfl state: %w", err)
	}
	return *s, nil
}

// CaptureProjections pulls one week of Sleeper projections, judges replay
// eligibility against nfl_kickoffs at capture time, and publishes the capture,
// its rows, its game cutoffs and (for the current week) player status
// observations in one transaction. A week whose final verified kickoff has
// passed is skipped without writing. A retry with the same CaptureKey returns
// the capture already published.
func (a *ProjectionActivities) CaptureProjections(ctx context.Context, params CaptureProjectionsParams) (ProjectionCaptureResult, error) {
	res := ProjectionCaptureResult{Season: params.Season, Week: params.Week, Trigger: params.Trigger}
	if params.CaptureKey == "" || params.Season == "" || params.Week < 1 || params.Week > LastRegularSeasonWeek {
		return res, fmt.Errorf("invalid capture params: %+v", params)
	}

	var existing models.SleeperProjectionCapture
	err := a.DB.WithContext(ctx).Where("capture_key = ?", params.CaptureKey).First(&existing).Error
	if err == nil {
		return resultFromCapture(res, existing), nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return res, fmt.Errorf("look up capture %s: %w", params.CaptureKey, err)
	}

	raw, err := a.Sleeper.GetProjections(ctx, params.Season, params.Week, fantasyPositions)
	if err != nil {
		return res, fmt.Errorf("fetch projections %s week %d: %w", params.Season, params.Week, err)
	}
	capturedAt := a.now()

	parsed, err := parseProjections(raw, params.Season, params.Week)
	if err != nil {
		return res, fmt.Errorf("projections %s week %d: %w", params.Season, params.Week, err)
	}
	res.SourceRows = len(raw)

	slate, err := a.loadSlate(ctx, params.Season, params.Week)
	if err != nil {
		return res, err
	}
	elig := judgeEligibility(parsed.rows, slate, capturedAt, params.Week > params.CurrentWeek)
	if elig.fullyStarted {
		res.Skipped = true
		res.SkipReason = fmt.Sprintf("final verified kickoff %s has passed", slate.final.Format(time.RFC3339))
		return res, nil
	}

	companyCounts := map[string]int{}
	for _, r := range parsed.rows {
		companyCounts[r.Company]++
	}
	var missing []string
	for _, c := range a.Companies {
		if companyCounts[c] == 0 {
			missing = append(missing, c)
		}
	}
	countsJSON, _ := json.Marshal(companyCounts)
	missingJSON, _ := json.Marshal(nonNil(missing))

	capture := models.SleeperProjectionCapture{
		CaptureKey:       params.CaptureKey,
		Season:           params.Season,
		TargetWeek:       params.Week,
		CapturedAt:       capturedAt,
		Source:           projectionSource,
		Trigger:          params.Trigger,
		WindowKickoffAt:  params.WindowKickoff,
		WeekPhase:        elig.phase,
		ReplayEligible:   elig.replayEligible,
		ReplayNote:       elig.note,
		RowCount:         len(parsed.rows),
		CompanyCounts:    countsJSON,
		MissingCompanies: missingJSON,
	}

	err = a.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ins := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "capture_key"}}, DoNothing: true}).Create(&capture)
		if ins.Error != nil {
			return fmt.Errorf("insert capture: %w", ins.Error)
		}
		if ins.RowsAffected == 0 {
			// A concurrent attempt published first.
			if err := tx.Where("capture_key = ?", params.CaptureKey).First(&capture).Error; err != nil {
				return fmt.Errorf("reload capture: %w", err)
			}
			res.Idempotent = true
			return nil
		}
		for i := range parsed.rows {
			parsed.rows[i].CaptureID = capture.ID
		}
		if err := tx.CreateInBatches(parsed.rows, 500).Error; err != nil {
			return fmt.Errorf("insert projection rows: %w", err)
		}
		games := elig.games
		for i := range games {
			games[i].CaptureID = capture.ID
		}
		if len(games) > 0 {
			if err := tx.CreateInBatches(games, 500).Error; err != nil {
				return fmt.Errorf("insert capture games: %w", err)
			}
		}
		if params.Week == params.CurrentWeek {
			obs := parsed.statuses
			for i := range obs {
				obs[i].CaptureID = capture.ID
				obs[i].ObservedAt = capturedAt
			}
			if len(obs) > 0 {
				if err := tx.CreateInBatches(obs, 500).Error; err != nil {
					return fmt.Errorf("insert status observations: %w", err)
				}
			}
			res.StatusObservations = len(obs)
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	if res.Idempotent {
		return resultFromCapture(res, capture), nil
	}

	res.CaptureID = capture.ID
	res.CapturedAt = capturedAt
	res.WeekPhase = elig.phase
	res.ReplayEligible = elig.replayEligible
	res.ReplayNote = elig.note
	res.Rows = len(parsed.rows)
	res.MetadataOnlyRows = parsed.metadataOnly
	res.CompanyCounts = companyCounts
	res.MissingCompanies = missing
	return res, nil
}

func resultFromCapture(res ProjectionCaptureResult, c models.SleeperProjectionCapture) ProjectionCaptureResult {
	res.Idempotent = true
	res.CaptureID = c.ID
	res.CapturedAt = c.CapturedAt
	res.WeekPhase = c.WeekPhase
	res.ReplayEligible = c.ReplayEligible
	res.ReplayNote = c.ReplayNote
	res.Rows = c.RowCount
	_ = json.Unmarshal(c.CompanyCounts, &res.CompanyCounts)
	_ = json.Unmarshal(c.MissingCompanies, &res.MissingCompanies)
	return res
}

type parsedProjections struct {
	rows         []models.SleeperPlayerProjection
	statuses     []models.SleeperPlayerStatusObservation
	metadataOnly int
}

// parseProjections validates a projection response and converts the
// fantasy-position rows. An empty response, a row for another week, a row
// missing its player or company, a nested player ID that disagrees with the
// row's, or a repeated player/company pair fails the whole response.
func parseProjections(raw []sleeper.Projection, season string, week int) (parsedProjections, error) {
	var out parsedProjections
	if len(raw) == 0 {
		return out, errors.New("empty projection response")
	}
	keep := make(map[string]bool, len(fantasyPositions))
	for _, p := range fantasyPositions {
		keep[p] = true
	}
	type key struct{ player, company string }
	seen := map[key]bool{}
	statusSeen := map[string]bool{}
	for i, r := range raw {
		if r.PlayerID == "" || r.Company == "" {
			return out, fmt.Errorf("malformed row %d: missing player_id or company", i)
		}
		if r.Season != season || r.Week != week {
			return out, fmt.Errorf("malformed row %d: player %s is for %s week %d", i, r.PlayerID, r.Season, r.Week)
		}
		if r.Player != nil && r.Player.PlayerID != "" && r.Player.PlayerID != r.PlayerID {
			return out, fmt.Errorf("malformed row %d: player_id %s but nested player_id %s", i, r.PlayerID, r.Player.PlayerID)
		}
		if r.Player == nil || !keep[r.Player.Position] {
			continue
		}
		k := key{r.PlayerID, r.Company}
		if seen[k] {
			return out, fmt.Errorf("duplicate row for player %s company %s", r.PlayerID, r.Company)
		}
		seen[k] = true

		row := models.SleeperPlayerProjection{
			SleeperPlayerID: r.PlayerID,
			Company:         r.Company,
			Position:        r.Player.Position,
			NflTeam:         string(r.Team),
			Opponent:        string(r.Opponent),
			GameID:          string(r.GameID),
		}
		if r.LastModified != nil {
			t := time.UnixMilli(*r.LastModified).UTC()
			row.ProviderLastModified = &t
		}
		kind, pts, err := classifyStats(r.Stats)
		if err != nil {
			return out, fmt.Errorf("malformed stats for player %s company %s: %w", r.PlayerID, r.Company, err)
		}
		row.RowKind = kind
		if kind == models.ProjectionRowKindMetadataOnly {
			out.metadataOnly++
		}
		row.PtsPPR, row.PtsHalfPPR, row.PtsStd = pts.PtsPPR, pts.PtsHalfPPR, pts.PtsStd
		if len(r.Stats) > 0 && string(r.Stats) != "null" {
			row.Stats = r.Stats
		}
		out.rows = append(out.rows, row)

		if !statusSeen[r.PlayerID] {
			statusSeen[r.PlayerID] = true
			obs := models.SleeperPlayerStatusObservation{
				SleeperPlayerID: r.PlayerID,
				Source:          projectionSource,
				NflTeam:         string(r.Player.Team),
				InjuryStatus:    string(r.Player.InjuryStatus),
				InjuryStartDate: string(r.Player.InjuryStartDate),
			}
			if r.Player.NewsUpdated != nil {
				t := time.UnixMilli(*r.Player.NewsUpdated).UTC()
				obs.NewsUpdatedAt = &t
			}
			out.statuses = append(out.statuses, obs)
		}
	}
	return out, nil
}

// classifyStats decides whether a stats object holds a projection. Sleeper
// sends rows whose stats only carry draft-ranking metadata (adp_*,
// pos_adp_*); those are metadata-only and keep null point totals.
func classifyStats(stats json.RawMessage) (string, weekStatPoints, error) {
	var pts weekStatPoints
	if len(stats) == 0 || string(stats) == "null" {
		return models.ProjectionRowKindMetadataOnly, pts, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(stats, &fields); err != nil {
		return "", pts, err
	}
	projected := false
	for k := range fields {
		if !strings.HasPrefix(k, "adp_") && !strings.HasPrefix(k, "pos_adp_") {
			projected = true
			break
		}
	}
	if !projected {
		return models.ProjectionRowKindMetadataOnly, pts, nil
	}
	if err := json.Unmarshal(stats, &pts); err != nil {
		return "", pts, err
	}
	return models.ProjectionRowKindProjection, pts, nil
}

// matchup is a pair of teams in alphabetical order.
type matchup struct{ a, b string }

func newMatchup(x, y string) matchup {
	if y < x {
		x, y = y, x
	}
	return matchup{x, y}
}

func (m matchup) String() string { return m.a + "-" + m.b }

// slate is the verified schedule for one week. Its completeness comes only
// from stored schedule evidence, never from which games a response contains.
type slate struct {
	games       map[matchup]time.Time
	unaccounted []string // teams without exactly one of a verified game or a bye
	first       time.Time
	final       time.Time
}

func (s slate) complete() bool { return len(s.games) > 0 && len(s.unaccounted) == 0 }

// loadSlate reads games and byes from one snapshot, so a schedule replaced
// between the two reads cannot produce a slate that was never stored.
func (a *ProjectionActivities) loadSlate(ctx context.Context, season string, week int) (slate, error) {
	var kickoffs []models.NFLKickoff
	var byes []models.NFLTeamBye
	err := a.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("season = ? AND week = ?", season, week).Find(&kickoffs).Error; err != nil {
			return fmt.Errorf("load kickoffs: %w", err)
		}
		if err := tx.Where("season = ? AND week = ?", season, week).Find(&byes).Error; err != nil {
			return fmt.Errorf("load byes: %w", err)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return slate{}, fmt.Errorf("load slate %s week %d: %w", season, week, err)
	}
	return buildSlate(kickoffs, byes), nil
}

// buildSlate accepts a game only when both teams' rows are verified, name
// each other, and agree on the kickoff.
func buildSlate(kickoffs []models.NFLKickoff, byes []models.NFLTeamBye) slate {
	byTeam := make(map[string]models.NFLKickoff, len(kickoffs))
	for _, k := range kickoffs {
		byTeam[k.Team] = k
	}
	s := slate{games: map[matchup]time.Time{}}
	playing := map[string]bool{}
	for team, k := range byTeam {
		other, ok := byTeam[k.Opponent]
		if !ok || team == k.Opponent || other.Opponent != team ||
			!k.Verified || !other.Verified || !k.KickoffAt.Equal(other.KickoffAt) {
			continue
		}
		playing[team] = true
		at := k.KickoffAt.UTC()
		s.games[newMatchup(team, k.Opponent)] = at
		if s.first.IsZero() || at.Before(s.first) {
			s.first = at
		}
		if at.After(s.final) {
			s.final = at
		}
	}
	onBye := map[string]bool{}
	for _, b := range byes {
		onBye[b.Team] = true
	}
	for _, team := range models.NFLTeams {
		_, scheduled := byTeam[team]
		if playing[team] == onBye[team] || (onBye[team] && scheduled) {
			s.unaccounted = append(s.unaccounted, team)
		}
	}
	return s
}

type eligibility struct {
	phase          string
	replayEligible *bool
	note           string
	games          []models.SleeperProjectionCaptureGame
	fullyStarted   bool
}

// matchGames resolves each game ID in a response to a verified matchup. Every
// row with the ID must name a team, and the teams and opponents named (Sleeper
// leaves opponent blank on metadata-only rows) must be exactly one verified
// pair. A matchup claimed by more than one ID is ambiguous, so none match.
func matchGames(rows []models.SleeperPlayerProjection, s slate) (ids []string, matched map[string]matchup) {
	named := map[string]map[string]bool{}
	blank := map[string]bool{}
	for _, r := range rows {
		if r.GameID == "" {
			continue
		}
		if named[r.GameID] == nil {
			named[r.GameID] = map[string]bool{}
			ids = append(ids, r.GameID)
		}
		if r.NflTeam == "" {
			blank[r.GameID] = true
			continue
		}
		named[r.GameID][r.NflTeam] = true
		if r.Opponent != "" {
			named[r.GameID][r.Opponent] = true
		}
	}
	sort.Strings(ids)

	matched = map[string]matchup{}
	claims := map[matchup]int{}
	for _, id := range ids {
		if blank[id] || len(named[id]) != 2 {
			continue
		}
		var teams []string
		for t := range named[id] {
			teams = append(teams, t)
		}
		m := newMatchup(teams[0], teams[1])
		if _, ok := s.games[m]; ok {
			matched[id] = m
			claims[m]++
		}
	}
	for id, m := range matched {
		if claims[m] > 1 {
			delete(matched, id)
		}
	}
	return ids, matched
}

// judgeEligibility compares capture time with the week's verified slate. Only
// a complete slate can make a week pregame, in-progress or fully started, and
// only a game ID matched to a verified matchup can be replay-eligible.
func judgeEligibility(rows []models.SleeperPlayerProjection, s slate, capturedAt time.Time, futureWeek bool) eligibility {
	var e eligibility
	var notes []string
	switch {
	case s.complete() && !capturedAt.Before(s.final):
		e.fullyStarted = true
		return e
	case s.complete() && capturedAt.Before(s.first):
		e.phase = models.WeekPhasePregame
	case s.complete():
		e.phase = models.WeekPhaseInProgress
		notes = append(notes, "week in progress at capture; first kickoff "+s.first.Format(time.RFC3339))
	case futureWeek:
		e.phase = models.WeekPhaseFuture
		notes = append(notes, "future week without a complete verified slate; replay eligibility unset")
	default:
		e.phase = models.WeekPhaseUnverified
		notes = append(notes, "no verified game or bye for "+strings.Join(s.unaccounted, ","))
	}

	ids, matched := matchGames(rows, s)
	var unmatched []string
	eligibleGames := 0
	for _, id := range ids {
		g := models.SleeperProjectionCaptureGame{GameID: id}
		m, ok := matched[id]
		if ok {
			at := s.games[m]
			g.TeamA, g.TeamB = m.a, m.b
			g.KickoffAt = &at
			g.KickoffVerified = true
		} else {
			unmatched = append(unmatched, id)
		}
		if e.phase != models.WeekPhaseFuture {
			eligible := s.complete() && ok && g.KickoffAt.After(capturedAt)
			g.ReplayEligible = &eligible
			if eligible {
				eligibleGames++
			}
		}
		e.games = append(e.games, g)
	}

	if e.phase != models.WeekPhaseFuture {
		eligible := eligibleGames > 0
		e.replayEligible = &eligible
		if s.complete() {
			if !eligible {
				notes = append(notes, "no replay-eligible games in response")
			}
			if len(unmatched) > 0 {
				notes = append(notes, "game IDs without one verified matchup: "+strings.Join(unmatched, ","))
			}
		}
	}
	e.note = strings.Join(notes, "; ")
	return e
}

// kickoffWindows returns the distinct verified kickoffs matching the filter.
func (a *ProjectionActivities) kickoffWindows(ctx context.Context, where string, args ...any) ([]KickoffWindow, error) {
	var windows []KickoffWindow
	err := a.DB.WithContext(ctx).Model(&models.NFLKickoff{}).
		Select("DISTINCT season, week, kickoff_at").
		Where("verified = ?", true).
		Where(where, args...).
		Order("kickoff_at").
		Scan(&windows).Error
	return windows, err
}

// uncoveredGames lists the window's scheduled games, by configured company,
// that lack coverage. A company covers a game when a capture taken in
// [since, kickoff) made the game replay-eligible at exactly that kickoff and
// holds at least one of the company's projections for it. Pregame retries and
// health reporting share this rule so a window cannot stop being retried and
// then be reported missed.
func (a *ProjectionActivities) uncoveredGames(ctx context.Context, w KickoffWindow, since time.Time) ([]string, error) {
	var kickoffs []models.NFLKickoff
	if err := a.DB.WithContext(ctx).
		Where("season = ? AND week = ? AND verified = ? AND kickoff_at = ?", w.Season, w.Week, true, w.KickoffAt.UTC()).
		Find(&kickoffs).Error; err != nil {
		return nil, fmt.Errorf("load window games: %w", err)
	}

	type coveredGame struct {
		TeamA   string
		TeamB   string
		Company string
	}
	var rows []coveredGame
	if err := a.DB.WithContext(ctx).Table("sleeper_projection_capture_games AS g").
		Select("DISTINCT g.team_a, g.team_b, p.company").
		Joins("JOIN sleeper_projection_captures AS c ON c.id = g.capture_id").
		Joins("JOIN sleeper_player_projections AS p ON p.capture_id = g.capture_id AND p.game_id = g.game_id").
		Where("c.season = ? AND c.target_week = ? AND c.captured_at >= ? AND c.captured_at < ?",
			w.Season, w.Week, since.UTC(), w.KickoffAt.UTC()).
		Where("g.replay_eligible = ? AND g.kickoff_at = ?", true, w.KickoffAt.UTC()).
		Where("p.row_kind = ? AND p.company IN ?", models.ProjectionRowKindProjection, a.Companies).
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load window coverage: %w", err)
	}
	covered := make(map[coveredGame]bool, len(rows))
	for _, r := range rows {
		covered[r] = true
	}

	missing := map[string]bool{}
	for _, k := range kickoffs {
		m := newMatchup(k.Team, k.Opponent)
		for _, company := range a.Companies {
			if !covered[coveredGame{m.a, m.b, company}] {
				missing[m.String()+" "+company] = true
			}
		}
	}
	out := make([]string, 0, len(missing))
	for m := range missing {
		out = append(out, m)
	}
	sort.Strings(out)
	return out, nil
}

// ListDueKickoffWindows returns verified windows that are within
// PregameCaptureLead of kickoff, have not kicked off, and still have a game
// some configured company has not covered since the lead time. Reading the schedule and captures
// on every call means moved kickoffs and failed or stranded attempts need no
// bookkeeping: the window is simply due, or not, on the next call.
func (a *ProjectionActivities) ListDueKickoffWindows(ctx context.Context) ([]KickoffWindow, error) {
	now := a.now()
	windows, err := a.kickoffWindows(ctx, "kickoff_at > ? AND kickoff_at <= ?", now, now.Add(PregameCaptureLead))
	if err != nil {
		return nil, fmt.Errorf("list due kickoff windows: %w", err)
	}
	due := []KickoffWindow{}
	for _, w := range windows {
		missing, err := a.uncoveredGames(ctx, w, w.KickoffAt.Add(-PregameCaptureLead))
		if err != nil {
			return nil, err
		}
		if len(missing) > 0 {
			due = append(due, w)
		}
	}
	return due, nil
}

// ReportProjectionHealth lists verified kickoff windows in the given weeks
// that have passed without every game being covered, for every configured
// company, by a replay-eligible capture taken within PregameCaptureMaxAge
// before kickoff. It also returns the age of the last published capture.
func (a *ProjectionActivities) ReportProjectionHealth(ctx context.Context, params ProjectionHealthParams) (ProjectionHealth, error) {
	now := a.now()
	var h ProjectionHealth
	windows, err := a.kickoffWindows(ctx, "season = ? AND week IN ? AND kickoff_at <= ?", params.Season, params.Weeks, now)
	if err != nil {
		return h, fmt.Errorf("list past kickoff windows: %w", err)
	}
	for _, w := range windows {
		missing, err := a.uncoveredGames(ctx, w, w.KickoffAt.Add(-PregameCaptureMaxAge))
		if err != nil {
			return h, err
		}
		if len(missing) > 0 {
			h.MissedWindows = append(h.MissedWindows, MissedWindow{KickoffWindow: w, Games: missing})
		}
	}

	var last models.SleeperProjectionCapture
	err = a.DB.WithContext(ctx).Order("captured_at DESC").First(&last).Error
	switch {
	case err == nil:
		h.LastCaptureAt = &last.CapturedAt
		h.LastCaptureAge = now.Sub(last.CapturedAt)
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return h, fmt.Errorf("load last capture: %w", err)
	}
	return h, nil
}

// PruneProjectionCaptures deletes captures older than RetentionDays that are
// not replay-eligible. Replay-eligible captures are kept indefinitely.
func (a *ProjectionActivities) PruneProjectionCaptures(ctx context.Context) (int64, error) {
	if a.RetentionDays <= 0 {
		return 0, nil
	}
	cutoff := a.now().AddDate(0, 0, -a.RetentionDays)
	var ids []int64
	if err := a.DB.WithContext(ctx).Model(&models.SleeperProjectionCapture{}).
		Where("captured_at < ? AND (replay_eligible IS NULL OR replay_eligible = ?)", cutoff, false).
		Pluck("id", &ids).Error; err != nil {
		return 0, fmt.Errorf("find prunable captures: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	err := a.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Delete children explicitly rather than relying on ON DELETE
		// CASCADE, which SQLite test databases do not enforce by default.
		for _, m := range []any{&models.SleeperPlayerProjection{}, &models.SleeperProjectionCaptureGame{}, &models.SleeperPlayerStatusObservation{}} {
			if err := tx.Where("capture_id IN ?", ids).Delete(m).Error; err != nil {
				return err
			}
		}
		return tx.Where("id IN ?", ids).Delete(&models.SleeperProjectionCapture{}).Error
	})
	if err != nil {
		return 0, fmt.Errorf("prune captures: %w", err)
	}
	return int64(len(ids)), nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
