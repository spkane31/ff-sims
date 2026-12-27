import type { TeamProjectionsResponse } from "../services/teamProjectionsService";

export interface MatchupProjection {
  home: number;
  away: number;
  firstWeek: number;
  lastWeek: number;
}

/**
 * The NFL scoring weeks a matchup covers. ESPN lists each matchup under its
 * first week, and the season's last matchup can span through the final
 * scoring week (both pilot leagues play a two-week championship).
 */
export function matchupScoringWeeks(week: number, lastMatchupWeek: number, finalScoringWeek: number): [number, number] {
  return [week, week === lastMatchupWeek && finalScoringWeek > week ? finalScoringWeek : week];
}

/**
 * Both teams' projected points for an upcoming matchup, summed over the weeks
 * it covers, or null when any of those weeks lacks a projection (including a
 * week that has already kicked off).
 */
export function matchupProjection(
  game: { year: number; week: number; completed: boolean; homeTeamESPNID: number; awayTeamESPNID: number },
  lastMatchupWeek: number,
  projections: TeamProjectionsResponse | null,
): MatchupProjection | null {
  if (!projections || game.completed || game.year !== projections.season) return null;
  const teamIdByESPN = new Map(projections.teams.map((team) => [team.espnId, team.teamId]));
  const [firstWeek, lastWeek] = matchupScoringWeeks(game.week, lastMatchupWeek, projections.finalScoringWeek);
  let home = 0;
  let away = 0;
  for (let week = firstWeek; week <= lastWeek; week++) {
    const projected = projections.weeks.find((entry) => entry.week === week);
    const points = (espnId: number) =>
      projected?.teams.find((team) => team.teamId === teamIdByESPN.get(espnId))?.points ?? null;
    const h = points(game.homeTeamESPNID);
    const a = points(game.awayTeamESPNID);
    if (h === null || a === null) return null;
    home += h;
    away += a;
  }
  return { home, away, firstWeek, lastWeek };
}
