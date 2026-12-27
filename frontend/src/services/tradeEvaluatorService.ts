import { apiClient } from "./apiClient";

// Types mirror backend/internal/api/handlers/trade_evaluations.go and
// backend/internal/tradeeval/tradeeval.go.

export type Scoring = "ppr" | "half_ppr" | "std";

export interface RosterSnapshotPlayer {
  /** null, and selectable false, when the ESPN player has no players row. */
  playerId: number | null;
  espnId: number;
  name: string;
  position: string;
  nflTeam: string;
  /** ESPN lineup slot label, e.g. "QB", "FLEX", "BE", "IR". */
  slot: string;
  selectable: boolean;
}

export interface RosterSnapshotTeam {
  teamId: number;
  name: string;
  players: RosterSnapshotPlayer[];
}

export interface RosterSnapshotResponse {
  season: number;
  capturedAt: string;
  teams: RosterSnapshotTeam[];
}

export interface TradeEvaluationRequest {
  scoring: Scoring;
  teams: [TradeSideRequest, TradeSideRequest];
}

export interface TradeSideRequest {
  teamId: number;
  sends: number[];
}

export type HorizonStatus = "ok" | "season_over";

export interface TradeDeadline {
  status: "open" | "passed" | "unknown";
  deadlineAt: string | null;
  hypothetical: boolean;
}

export interface RosterMove {
  kind: "drop" | "ir_full";
  count: number;
}

export interface TradeTeamResult {
  teamId: number;
  name: string;
  sends: number[];
  receives: number[];
  rosterMoves: RosterMove[];
  /** Sum over evaluated weeks only. */
  totalChange: number;
}

export interface Starter {
  slot: string;
  /** null when no player could fill the slot. */
  playerId: number | null;
  points: number | null;
}

export interface LineupResult {
  points: number;
  starters: Starter[];
  unprojected: number[];
}

export interface TeamWeek {
  teamId: number;
  /** null when the week has no projections. */
  change: number | null;
  before?: LineupResult;
  after?: LineupResult;
}

export interface WeekResult {
  week: number;
  projections: "available" | "unavailable";
  projectionsCapturedAt: string | null;
  teams: [TeamWeek, TeamWeek];
}

export interface TradeEvaluationResponse {
  leagueId: number;
  season: number;
  scoring: Scoring;
  projectionCompany: string;
  rosterCapturedAt: string;
  horizon: { status: HorizonStatus; firstWeek: number; lastWeek: number };
  tradeDeadline: TradeDeadline;
  teams: [TradeTeamResult, TradeTeamResult];
  weeks: WeekResult[];
  evaluatedWeeks: number;
  horizonWeeks: number;
}

export const tradeEvaluatorService = {
  getRosterSnapshot: (leagueId: number) =>
    apiClient.get<RosterSnapshotResponse>(`/leagues/${leagueId}/roster-snapshot`),
  evaluate: (leagueId: number, request: TradeEvaluationRequest) =>
    apiClient.post<TradeEvaluationResponse>(`/leagues/${leagueId}/trade-evaluations`, request),
};
