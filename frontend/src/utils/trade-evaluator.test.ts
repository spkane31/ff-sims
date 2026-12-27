import assert from "node:assert/strict";
import test from "node:test";
import { ApiError } from "../services/apiClient";
import type {
  LineupResult,
  RosterSnapshotResponse,
  TradeEvaluationResponse,
  TradeTeamResult,
} from "../services/tradeEvaluatorService";
import {
  createRequestTracker,
  evaluationProblem,
  formatChange,
  isActiveScoring,
  parseTradeQuery,
  queuedRerun,
  resultView,
  scoringChangeAction,
  rosterMatchesResult,
  rosterMoveNotes,
  slotGroup,
  starterRows,
  teamSummary,
  tradeKey,
  tradeQuery,
  tradeRequest,
  validateTrade,
} from "./trade-evaluator";

// Made-up league: two teams, no real names.
const roster: RosterSnapshotResponse = {
  season: 2026,
  capturedAt: "2026-12-22T11:00:03.955577Z",
  teams: [
    {
      teamId: 9,
      name: "Team Alpha",
      players: [
        { playerId: 101, espnId: 1, name: "Alpha QB", position: "QB", nflTeam: "AAA", slot: "QB", selectable: true },
        { playerId: 102, espnId: 2, name: "Alpha WR", position: "WR", nflTeam: "AAA", slot: "WR", selectable: true },
        { playerId: 103, espnId: 3, name: "Alpha RB", position: "RB", nflTeam: "AAA", slot: "RB", selectable: true },
        { playerId: null, espnId: 4, name: "", position: "", nflTeam: "", slot: "BE", selectable: false },
      ],
    },
    {
      teamId: 10,
      name: "Team Beta",
      players: [
        { playerId: 201, espnId: 11, name: "Beta RB", position: "RB", nflTeam: "BBB", slot: "RB", selectable: true },
        { playerId: 202, espnId: 12, name: "Beta TE", position: "TE", nflTeam: "BBB", slot: "BE", selectable: true },
      ],
    },
  ],
};

test("a shared two-for-one keeps both players when one has left the team, and flags that one", () => {
  // 102 is still on team 9; 999 is not on any roster.
  const state = parseTradeQuery({ a: "9", b: "10", send_a: "102,999", send_b: "201", scoring: "half_ppr" });

  assert.deepEqual(state.sendA, ["102", "999"]);
  assert.deepEqual(validateTrade(state, roster), [{ kind: "not_on_team", side: "a", id: "999" }]);
  const built = tradeRequest(state, roster);
  assert.equal("request" in built, false, "a flagged trade must not be evaluated");
});

test("query parsing deduplicates, keeps bad IDs for flagging, and accepts repeated params", () => {
  const state = parseTradeQuery({ a: "9", b: "10", send_a: ["102", "102,abc"], send_b: "" });

  assert.deepEqual(state.sendA, ["102", "abc"]);
  assert.deepEqual(state.sendB, []);
  assert.deepEqual(validateTrade(state, roster), [{ kind: "bad_id", side: "a", id: "abc" }]);
});

test("the trade round-trips through the URL query", () => {
  const state = parseTradeQuery({ a: "9", b: "10", send_a: "103,102", send_b: "201", scoring: "std" });
  assert.deepEqual(parseTradeQuery(tradeQuery(state)), state);
  assert.deepEqual(tradeQuery({ ...state, sendB: [], scoring: undefined }), { a: "9", b: "10", send_a: "103,102" });
});

test("the same team on both sides, an unknown team, sends without a team and bad scoring are flagged", () => {
  assert.deepEqual(
    validateTrade(parseTradeQuery({ a: "9", b: "9", send_a: "102" }), roster),
    [{ kind: "same_team" }],
  );
  assert.deepEqual(
    validateTrade(parseTradeQuery({ a: "77", send_a: "102", send_b: "201", scoring: "full" }), roster),
    [
      { kind: "unknown_team", side: "a", id: "77" },
      { kind: "sends_without_team", side: "b" },
      { kind: "bad_scoring", value: "full" },
    ],
  );
});

test("a valid trade builds the POST body, and an incomplete one says what is missing", () => {
  const built = tradeRequest(parseTradeQuery({ a: "9", b: "10", send_a: "102,103", send_b: "201" }), roster);
  assert.deepEqual(built, {
    request: { scoring: "ppr", teams: [{ teamId: 9, sends: [102, 103] }, { teamId: 10, sends: [201] }] },
  });

  assert.deepEqual(tradeRequest(parseTradeQuery({ a: "9" }), roster), { reason: "Pick a team for each side." });
  assert.deepEqual(tradeRequest(parseTradeQuery({ a: "9", b: "10" }), roster), { reason: "Pick at least one player." });
});

test("the trade key ignores send order but not players or scoring", () => {
  const base = parseTradeQuery({ a: "9", b: "10", send_a: "102,103", send_b: "201" });
  assert.equal(tradeKey(base), tradeKey({ ...base, sendA: ["103", "102"] }));
  assert.notEqual(tradeKey(base), tradeKey({ ...base, sendA: ["102"] }));
  assert.notEqual(tradeKey(base), tradeKey({ ...base, scoring: "std" }));
});

test("a response for an older request or a changed trade is not applied", () => {
  const tracker = createRequestTracker();
  const first = tracker.start("trade-1");
  const second = tracker.start("trade-2");

  assert.equal(tracker.accepts(first, "trade-2"), false, "older request");
  assert.equal(tracker.accepts(second, "trade-3"), false, "trade changed while pending");
  assert.equal(tracker.accepts(second, "trade-2"), true);
  // A rejected newest request must still settle the page; an older one must not.
  assert.equal(tracker.isLatest(second), true);
  assert.equal(tracker.isLatest(first), false);
});

function teamResult(overrides: Partial<TradeTeamResult> = {}): TradeTeamResult {
  return { teamId: 9, name: "Team Alpha", sends: [102], receives: [201], rosterMoves: [], totalChange: 0, ...overrides };
}

function evaluation(overrides: Partial<TradeEvaluationResponse> = {}): TradeEvaluationResponse {
  return {
    leagueId: 1,
    season: 2026,
    scoring: "ppr",
    projectionCompany: "rotowire",
    rosterCapturedAt: roster.capturedAt,
    horizon: { status: "ok", firstWeek: 16, lastWeek: 17 },
    tradeDeadline: { status: "passed", deadlineAt: "2026-12-04T08:00:00Z", hypothetical: true },
    teams: [teamResult(), teamResult({ teamId: 10, name: "Team Beta", sends: [201], receives: [102] })],
    weeks: [],
    evaluatedWeeks: 0,
    horizonWeeks: 2,
    ...overrides,
  };
}

test("zero evaluated weeks reads No projections, not a zero change", () => {
  assert.deepEqual(teamSummary(evaluation(), 9), {
    total: "No projections",
    weeks: "0 of 2 weeks",
    caveat: null,
  });
  assert.deepEqual(
    teamSummary(evaluation({ horizon: { status: "season_over", firstWeek: 18, lastWeek: 17 }, horizonWeeks: 0 }), 9),
    { total: "No weeks left", weeks: "0 of 0 weeks", caveat: null },
  );
});

test("a team that must drop a player says its points come before the drop", () => {
  const result = evaluation({
    teams: [
      teamResult({ sends: [102, 103], totalChange: -18.62 }),
      teamResult({ teamId: 10, sends: [201], receives: [102, 103], totalChange: 11.7, rosterMoves: [{ kind: "drop", count: 1 }] }),
    ],
    evaluatedWeeks: 2,
  });

  assert.deepEqual(teamSummary(result, 9), { total: "−18.62", weeks: "2 of 2 weeks", caveat: null });
  assert.deepEqual(teamSummary(result, 10), {
    total: "+11.70",
    weeks: "2 of 2 weeks",
    caveat: "Projected before the required drop.",
  });
  assert.deepEqual(rosterMoveNotes(result.teams[1].rosterMoves), [
    "Must drop 1 player to get back under the roster limit. Projected points assume no drop yet, so they can be higher than the team would really score.",
  ]);
});

test("IR overflow is explained", () => {
  assert.deepEqual(rosterMoveNotes([{ kind: "ir_full", count: 2 }]), [
    "2 received IR players have no open IR slot and count against the roster.",
  ]);
  assert.deepEqual(rosterMoveNotes([]), []);
});

test("starter rows pair slots and mark who moves in and out", () => {
  const before: LineupResult = {
    points: 30,
    starters: [
      { slot: "WR", playerId: 102, points: 15 },
      { slot: "FLEX", playerId: 103, points: 15 },
    ],
    unprojected: [],
  };
  const after: LineupResult = {
    points: 32,
    starters: [
      { slot: "WR", playerId: null, points: null },
      { slot: "FLEX", playerId: 201, points: 32 },
    ],
    unprojected: [],
  };
  const names = new Map([[102, "Alpha WR"], [103, "Alpha RB"], [201, "Beta RB"]]);

  assert.deepEqual(starterRows(before, after, (id) => names.get(id) ?? `Player ${id}`), [
    {
      slot: "WR",
      before: { playerId: 102, name: "Alpha WR", points: 15, moved: true },
      after: null,
    },
    {
      slot: "FLEX",
      before: { playerId: 103, name: "Alpha RB", points: 15, moved: true },
      after: { playerId: 201, name: "Beta RB", points: 32, moved: true },
    },
  ]);
});

test("changes format with a sign, and a week without projections says so", () => {
  assert.equal(formatChange(3), "+3.00");
  assert.equal(formatChange(-3.005), "−3.01");
  assert.equal(formatChange(0), "0.00");
  assert.equal(formatChange(null), "No projections");
});

test("API errors map to messages, and 422 asks for a roster reload", () => {
  assert.deepEqual(evaluationProblem(new ApiError(404, "Not Found", { error: "no snapshot" })), {
    message: "This league has no roster snapshot yet, so trades can't be evaluated.",
    reloadRoster: false,
    retry: false,
  });
  assert.deepEqual(evaluationProblem(new ApiError(503, "Service Unavailable", { error: "schedule_unavailable", week: 16 })), {
    message: "The Week 16 NFL schedule isn't loaded yet, so this trade can't be evaluated.",
    reloadRoster: false,
    retry: true,
  });
  assert.deepEqual(evaluationProblem(new ApiError(503, "Service Unavailable", { error: "timeout" })), {
    message: "The evaluation took too long. Try again.",
    reloadRoster: false,
    retry: true,
  });
  assert.deepEqual(evaluationProblem(new ApiError(429, "Too Many Requests", null)), {
    message: "Too many evaluations are running. Try again in a moment.",
    reloadRoster: false,
    retry: true,
  });
  assert.deepEqual(evaluationProblem(new ApiError(422, "Unprocessable Entity", null)), {
    message: "Rosters changed since this page loaded. Check the trade and evaluate again.",
    reloadRoster: true,
    retry: false,
  });
  assert.deepEqual(evaluationProblem(new Error("network down")), {
    message: "The trade couldn't be evaluated.",
    reloadRoster: false,
    retry: true,
  });
});

test("the roster and an evaluation match only when both read the same snapshot", () => {
  assert.equal(rosterMatchesResult(roster, evaluation()), true);
  assert.equal(rosterMatchesResult(roster, evaluation({ rosterCapturedAt: "2026-12-23T11:00:02.1Z" })), false);
});

test("a result is current only while it matches the live roster, the trade on screen and a valid form", () => {
  const key = tradeKey(parseTradeQuery({ a: "9", b: "10", send_a: "102", send_b: "201" }));
  const valid = parseTradeQuery({ a: "9", b: "10", send_a: "102", send_b: "201" });
  const shown = { key, result: evaluation() };

  assert.deepEqual(resultView(shown, roster, validateTrade(valid, roster), key), { kind: "current" });
  assert.deepEqual(resultView(shown, roster, [], tradeKey({ ...valid, sendB: ["202"] })), { kind: "outdated" });

  // The trade key reads bogus scoring as PPR, so the flagged form must still mark the result stale.
  const bogus = { ...valid, scoring: "bogus" };
  assert.equal(tradeKey(bogus), key);
  assert.deepEqual(resultView(shown, roster, validateTrade(bogus, roster), tradeKey(bogus)), { kind: "outdated" });

  // A retry during a roster refresh can return a result from the older snapshot; once the
  // newer roster lands it must not show as current.
  const refreshed = { ...roster, capturedAt: "2026-12-23T11:00:02.1Z" };
  assert.deepEqual(resultView(shown, refreshed, [], key), { kind: "roster_changed", rosterCapturedAt: refreshed.capturedAt });
  // A result from a newer snapshot than the page names the result's capture time.
  const newer = { key, result: evaluation({ rosterCapturedAt: refreshed.capturedAt }) };
  assert.deepEqual(resultView(newer, roster, [], key), { kind: "roster_changed", rosterCapturedAt: refreshed.capturedAt });
});

test("the active scoring preset is the one in the URL, PPR when missing, and none when invalid", () => {
  assert.equal(isActiveScoring({ sendA: [], sendB: [] }, "ppr"), true);
  assert.equal(isActiveScoring({ sendA: [], sendB: [], scoring: "std" }, "std"), true);
  assert.equal(isActiveScoring({ sendA: [], sendB: [], scoring: "std" }, "ppr"), false);
  assert.equal(isActiveScoring({ sendA: [], sendB: [], scoring: "bogus" }, "ppr"), false);
});

test("picker groups follow the evaluator's starting slots, so reserve slots are not starters", () => {
  for (const slot of ["QB", "RB", "RB/WR", "WR/TE", "OP", "FLEX", "D/ST", "K", "P", "HC"]) assert.equal(slotGroup(slot), "starter", slot);
  assert.equal(slotGroup("BE"), "bench");
  assert.equal(slotGroup("IR"), "ir");
  for (const slot of ["ER", "Rookie", "SLOT_30"]) assert.equal(slotGroup(slot), "reserve", slot);
});

test("a scoring change re-runs the trade on screen now, or after a roster refresh finishes", () => {
  const ppr = tradeKey(parseTradeQuery({ a: "9", b: "10", send_a: "102" }));
  const half = tradeKey(parseTradeQuery({ a: "9", b: "10", send_a: "102", scoring: "half_ppr" }));
  const idle = { shownKey: null, pendingKey: null, queuedKey: null, currentKey: ppr, refreshing: false };

  assert.equal(scoringChangeAction(idle), "none", "nothing evaluated yet");
  assert.equal(scoringChangeAction({ ...idle, shownKey: ppr }), "rerun");
  assert.equal(scoringChangeAction({ ...idle, pendingKey: ppr }), "rerun");
  assert.equal(scoringChangeAction({ ...idle, shownKey: "other" }), "none", "the result is for a different trade");
  // During a refresh the request would read the roster being replaced, so it waits.
  assert.equal(scoringChangeAction({ ...idle, shownKey: ppr, refreshing: true }), "queue");
  // A second change during the same refresh keeps the queued re-run for the newest scoring.
  assert.equal(scoringChangeAction({ ...idle, shownKey: ppr, queuedKey: half, currentKey: half, refreshing: true }), "queue");

  assert.equal(queuedRerun(half, half, true), "wait");
  assert.equal(queuedRerun(half, half, false), "run");
  assert.equal(queuedRerun(half, ppr, false), "drop", "the trade changed during the refresh");
  assert.equal(queuedRerun(null, ppr, false), "none");
});
