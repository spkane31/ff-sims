import { apiClient } from "./apiClient";
import type { Scoring } from "./tradeEvaluatorService";

export interface TeamProjectionsTeam {
  teamId: number;
  espnId: number;
  name: string;
}

export interface ProjectedWeek {
  week: number;
  projections: "available" | "unavailable";
  projectionsCapturedAt: string | null;
  teams: { teamId: number; points: number | null }[];
}

export interface TeamProjectionsResponse {
  leagueId: number;
  season: number;
  scoring: Scoring;
  projectionCompany: string;
  rosterCapturedAt: string;
  finalScoringWeek: number;
  horizon: { status: "ok" | "season_over" | "schedule_unavailable"; firstWeek: number; lastWeek: number };
  teams: TeamProjectionsTeam[];
  weeks: ProjectedWeek[];
}

export const teamProjectionsService = {
  get: (leagueId: number) => apiClient.get<TeamProjectionsResponse>(`/leagues/${leagueId}/team-projections`),
};
