import assert from "node:assert/strict";
import test from "node:test";
import type { ProjectedWeek, TeamProjectionsResponse } from "../services/teamProjectionsService";
import { matchupProjection, matchupScoringWeeks } from "./matchup-projections";

// Made-up league: teams with ESPN IDs 1 and 2, weeks 15 to 17 projected.
function projections(overrides: Partial<TeamProjectionsResponse> = {}): TeamProjectionsResponse {
  const week = (n: number, a: number | null, b: number | null): ProjectedWeek => ({
    week: n,
    projections: a === null ? "unavailable" : "available",
    projectionsCapturedAt: a === null ? null : "2026-12-26T10:00:00Z",
    teams: [{ teamId: 11, points: a }, { teamId: 12, points: b }],
  });
  return {
    leagueId: 1,
    season: 2026,
    scoring: "ppr",
    projectionCompany: "rotowire",
    rosterCapturedAt: "2026-12-26T11:00:00Z",
    finalScoringWeek: 17,
    horizon: { status: "ok", firstWeek: 15, lastWeek: 17 },
    teams: [{ teamId: 11, espnId: 1, name: "Team Alpha" }, { teamId: 12, espnId: 2, name: "Team Beta" }],
    weeks: [week(15, 120.5, 110.25), week(16, 100, 90), week(17, 101, 95.5)],
    ...overrides,
  };
}

const game = (week: number, completed = false) => ({ year: 2026, week, completed, homeTeamESPNID: 1, awayTeamESPNID: 2 });

test("a regular-season matchup shows both teams' projection for its week", () => {
  assert.deepEqual(matchupProjection(game(15), 16, projections()), { home: 120.5, away: 110.25, firstWeek: 15, lastWeek: 15 });
});

test("the season's last matchup covers every scoring week through the final one", () => {
  // Both pilot leagues list their championship as matchup week 16 but score weeks 16 and 17.
  assert.deepEqual(matchupScoringWeeks(16, 16, 17), [16, 17]);
  assert.deepEqual(matchupScoringWeeks(15, 16, 17), [15, 15]);
  assert.deepEqual(matchupProjection(game(16), 16, projections()), { home: 201, away: 185.5, firstWeek: 16, lastWeek: 17 });
});

test("no projection for a completed game, another season, or a week already under way", () => {
  assert.equal(matchupProjection(game(15, true), 16, projections()), null);
  assert.equal(matchupProjection({ ...game(15), year: 2025 }, 16, projections()), null);
  // Week 16 has kicked off, so the horizon starts at 17 and the championship can't be projected whole.
  const started = projections({ horizon: { status: "ok", firstWeek: 17, lastWeek: 17 }, weeks: projections().weeks.slice(2) });
  assert.equal(matchupProjection(game(16), 16, started), null);
});

test("no projection when a week has no capture or a team is missing", () => {
  const gap = projections();
  gap.weeks[1] = { ...gap.weeks[1], projections: "unavailable" as const, projectionsCapturedAt: null, teams: gap.weeks[1].teams.map((t) => ({ ...t, points: null })) };
  assert.equal(matchupProjection(game(16), 16, gap), null);
  assert.equal(matchupProjection({ ...game(15), awayTeamESPNID: 9 }, 16, projections()), null);
  assert.equal(matchupProjection(game(15), 16, null), null);
});
