import { ApiError } from "../services/apiClient";
import type {
  LineupResult,
  RosterMove,
  RosterSnapshotResponse,
  Scoring,
  TradeEvaluationRequest,
  TradeEvaluationResponse,
} from "../services/tradeEvaluatorService";

export type Side = "a" | "b";

/**
 * The trade as written in the URL. IDs stay strings so a bad or stale value
 * can be shown and removed by the user instead of silently dropped, which
 * would change the terms of a shared trade.
 */
export interface TradeState {
  teamA?: string;
  teamB?: string;
  sendA: string[];
  sendB: string[];
  scoring?: string;
}

export type TradeProblem =
  | { kind: "same_team" }
  | { kind: "unknown_team"; side: Side; id: string }
  | { kind: "sends_without_team"; side: Side }
  | { kind: "bad_id"; side: Side; id: string }
  | { kind: "not_on_team"; side: Side; id: string }
  | { kind: "bad_scoring"; value: string };

type Query = Record<string, string | string[] | undefined>;

export const SCORING_OPTIONS: { value: Scoring; label: string }[] = [
  { value: "ppr", label: "PPR" },
  { value: "half_ppr", label: "Half-PPR" },
  { value: "std", label: "Standard" },
];

function isScoring(value: string | undefined): value is Scoring {
  return SCORING_OPTIONS.some((option) => option.value === value);
}

export function scoringOf(state: TradeState): Scoring {
  return isScoring(state.scoring) ? state.scoring : "ppr";
}

/** The preset the URL names, PPR when it names none; an invalid value matches no preset. */
export function isActiveScoring(state: TradeState, scoring: Scoring): boolean {
  return (state.scoring ?? "ppr") === scoring;
}

// Lineup slots that score, matching isStartingSlot in backend/internal/tradeeval:
// ESPN position slots 0-19 and FLEX. Bench, IR and the reserve slots (ER,
// Rookie and any unnamed slot) do not.
const STARTING_SLOTS = new Set([
  "QB", "TQB", "RB", "RB/WR", "WR", "WR/TE", "TE", "OP", "DT", "DE", "LB", "DL", "CB", "S", "DB", "DP", "D/ST", "K", "P", "HC", "FLEX",
]);

export type SlotGroup = "starter" | "bench" | "ir" | "reserve";

export function slotGroup(slot: string): SlotGroup {
  if (STARTING_SLOTS.has(slot)) return "starter";
  if (slot === "BE") return "bench";
  if (slot === "IR") return "ir";
  return "reserve";
}

function single(value: string | string[] | undefined): string | undefined {
  const raw = Array.isArray(value) ? value[0] : value;
  return raw ? raw : undefined;
}

function idList(value: string | string[] | undefined): string[] {
  const parts = (Array.isArray(value) ? value : [value ?? ""]).flatMap((entry) => entry.split(","));
  return [...new Set(parts.map((part) => part.trim()).filter(Boolean))];
}

export function parseTradeQuery(query: Query): TradeState {
  return {
    teamA: single(query.a),
    teamB: single(query.b),
    sendA: idList(query.send_a),
    sendB: idList(query.send_b),
    scoring: single(query.scoring),
  };
}

/** The query keys for a trade; empty parts are left out. */
export function tradeQuery(state: TradeState): Record<string, string> {
  const query: Record<string, string> = {};
  if (state.teamA) query.a = state.teamA;
  if (state.teamB) query.b = state.teamB;
  if (state.sendA.length) query.send_a = state.sendA.join(",");
  if (state.sendB.length) query.send_b = state.sendB.join(",");
  if (state.scoring) query.scoring = state.scoring;
  return query;
}

function sideOf(state: TradeState, side: Side) {
  return side === "a"
    ? { team: state.teamA, sends: state.sendA }
    : { team: state.teamB, sends: state.sendB };
}

export function validateTrade(state: TradeState, roster: RosterSnapshotResponse): TradeProblem[] {
  const problems: TradeProblem[] = [];
  if (state.teamA && state.teamA === state.teamB) problems.push({ kind: "same_team" });
  for (const side of ["a", "b"] as const) {
    const { team: teamId, sends } = sideOf(state, side);
    const team = roster.teams.find((entry) => String(entry.teamId) === teamId);
    if (teamId && !team) problems.push({ kind: "unknown_team", side, id: teamId });
    if (!teamId && sends.length) problems.push({ kind: "sends_without_team", side });
    for (const id of sends) {
      if (!/^\d+$/.test(id) || Number(id) <= 0) {
        problems.push({ kind: "bad_id", side, id });
      } else if (team && !team.players.some((player) => player.selectable && String(player.playerId) === id)) {
        problems.push({ kind: "not_on_team", side, id });
      }
    }
  }
  if (state.scoring && !isScoring(state.scoring)) problems.push({ kind: "bad_scoring", value: state.scoring });
  return problems;
}

export function tradeRequest(
  state: TradeState,
  roster: RosterSnapshotResponse,
): { request: TradeEvaluationRequest } | { reason: string } {
  if (validateTrade(state, roster).length) return { reason: "Fix the flagged selections first." };
  if (!state.teamA || !state.teamB) return { reason: "Pick a team for each side." };
  if (!state.sendA.length && !state.sendB.length) return { reason: "Pick at least one player." };
  return {
    request: {
      scoring: scoringOf(state),
      teams: [
        { teamId: Number(state.teamA), sends: state.sendA.map(Number) },
        { teamId: Number(state.teamB), sends: state.sendB.map(Number) },
      ],
    },
  };
}

/** Identifies what a request evaluates; send order does not matter. */
export function tradeKey(state: TradeState): string {
  const sorted = (ids: string[]) => [...ids].sort().join(",");
  return [state.teamA ?? "", sorted(state.sendA), state.teamB ?? "", sorted(state.sendB), scoringOf(state)].join("|");
}

export interface RequestToken {
  id: number;
  key: string;
}

/**
 * Only the newest request may update the page, and only while the trade it
 * was sent for is still the one on screen.
 */
export function createRequestTracker() {
  let latest = 0;
  return {
    start(key: string): RequestToken {
      latest += 1;
      return { id: latest, key };
    },
    accepts(token: RequestToken, currentKey: string) {
      return token.id === latest && token.key === currentKey;
    },
    /** No request started after this one, so its outcome settles the page. */
    isLatest(token: RequestToken) {
      return token.id === latest;
    },
  };
}

export function rosterMatchesResult(roster: RosterSnapshotResponse, result: TradeEvaluationResponse) {
  return Date.parse(roster.capturedAt) === Date.parse(result.rosterCapturedAt);
}

export type ResultView =
  /** The result read a different snapshot than the roster on screen; the time is the newer one. */
  | { kind: "roster_changed"; rosterCapturedAt: string }
  | { kind: "current" }
  | { kind: "outdated" };

/**
 * How to show a finished evaluation, judged against the live roster and form
 * rather than the ones the request started with, so a slow request or a
 * roster refresh can never leave a stale result marked current.
 */
export function resultView(
  shown: { key: string; result: TradeEvaluationResponse },
  roster: RosterSnapshotResponse,
  problems: TradeProblem[],
  currentKey: string,
): ResultView {
  if (!rosterMatchesResult(roster, shown.result)) {
    const newer = Date.parse(shown.result.rosterCapturedAt) > Date.parse(roster.capturedAt) ? shown.result.rosterCapturedAt : roster.capturedAt;
    return { kind: "roster_changed", rosterCapturedAt: newer };
  }
  return shown.key === currentKey && problems.length === 0 ? { kind: "current" } : { kind: "outdated" };
}

/**
 * What a scoring change does to the evaluation. It re-runs only when the
 * result on screen, the request in flight or an already queued re-run is for
 * the trade on screen. During a roster refresh the re-run is queued, because
 * the request would be checked against the roster being replaced.
 */
export function scoringChangeAction(input: {
  shownKey: string | null;
  pendingKey: string | null;
  queuedKey: string | null;
  currentKey: string;
  refreshing: boolean;
}): "rerun" | "queue" | "none" {
  const { shownKey, pendingKey, queuedKey, currentKey, refreshing } = input;
  if (shownKey !== currentKey && pendingKey !== currentKey && queuedKey !== currentKey) return "none";
  return refreshing ? "queue" : "rerun";
}

/** Whether a queued re-run fires now, keeps waiting, or is dropped because the trade changed. */
export function queuedRerun(queuedKey: string | null, currentKey: string, refreshing: boolean): "none" | "wait" | "run" | "drop" {
  if (queuedKey === null) return "none";
  if (refreshing) return "wait";
  return queuedKey === currentKey ? "run" : "drop";
}

export interface EvaluationProblem {
  message: string;
  reloadRoster: boolean;
  retry: boolean;
}

function errorCode(body: unknown): { error?: unknown; week?: unknown } {
  return body && typeof body === "object" ? (body as { error?: unknown; week?: unknown }) : {};
}

export function evaluationProblem(error: unknown): EvaluationProblem {
  const problem = (message: string, retry: boolean, reloadRoster = false) => ({ message, reloadRoster, retry });
  if (!(error instanceof ApiError)) return problem("The trade couldn't be evaluated.", true);
  const body = errorCode(error.body);
  switch (error.status) {
    case 404:
      return problem("This league has no roster snapshot yet, so trades can't be evaluated.", false);
    case 422:
      return problem("Rosters changed since this page loaded. Check the trade and evaluate again.", false, true);
    case 429:
      return problem("Too many evaluations are running. Try again in a moment.", true);
    case 503:
      if (body.error === "schedule_unavailable" && typeof body.week === "number") {
        return problem(`The Week ${body.week} NFL schedule isn't loaded yet, so this trade can't be evaluated.`, true);
      }
      return problem("The evaluation took too long. Try again.", true);
    default:
      return problem("The trade couldn't be evaluated.", true);
  }
}

export function formatChange(value: number | null): string {
  if (value === null) return "No projections";
  const rounded = Math.round((Math.abs(value) + Number.EPSILON) * 100) / 100;
  if (rounded === 0) return "0.00";
  return `${value > 0 ? "+" : "−"}${rounded.toFixed(2)}`;
}

function plural(count: number, one: string, many: string) {
  return `${count} ${count === 1 ? one : many}`;
}

export function rosterMoveNotes(moves: RosterMove[]): string[] {
  return moves.map((move) =>
    move.kind === "drop"
      ? `Must drop ${plural(move.count, "player", "players")} to get back under the roster limit. Projected points assume no drop yet, so they can be higher than the team would really score.`
      : `${plural(move.count, "received IR player has", "received IR players have")} no open IR slot and ${move.count === 1 ? "counts" : "count"} against the roster.`,
  );
}

export interface TeamSummary {
  total: string;
  weeks: string;
  caveat: string | null;
}

export function teamSummary(result: TradeEvaluationResponse, teamId: number): TeamSummary {
  const team = result.teams.find((entry) => entry.teamId === teamId);
  const total = result.horizon.status === "season_over"
    ? "No weeks left"
    : result.evaluatedWeeks === 0 || !team
      ? "No projections"
      : formatChange(team.totalChange);
  return {
    total,
    weeks: `${result.evaluatedWeeks} of ${result.horizonWeeks} weeks`,
    caveat: team?.rosterMoves?.some((move) => move.kind === "drop") ? "Projected before the required drop." : null,
  };
}

export interface StarterCell {
  playerId: number;
  name: string;
  points: number | null;
  /** True when the player starts on only one side of the trade. */
  moved: boolean;
}

export interface StarterRow {
  slot: string;
  before: StarterCell | null;
  after: StarterCell | null;
}

export function starterRows(
  before: LineupResult,
  after: LineupResult,
  name: (playerId: number) => string,
): StarterRow[] {
  const ids = (lineup: LineupResult) => new Set(lineup.starters.map((starter) => starter.playerId));
  const beforeIds = ids(before);
  const afterIds = ids(after);
  const cell = (starter: LineupResult["starters"][number] | undefined, other: Set<number | null>): StarterCell | null =>
    starter?.playerId == null
      ? null
      : { playerId: starter.playerId, name: name(starter.playerId), points: starter.points, moved: !other.has(starter.playerId) };
  const rows = Math.max(before.starters.length, after.starters.length);
  return Array.from({ length: rows }, (_, index) => ({
    slot: before.starters[index]?.slot ?? after.starters[index]?.slot ?? "",
    before: cell(before.starters[index], afterIds),
    after: cell(after.starters[index], beforeIds),
  }));
}
