import type { GameLogEntry, PlayerProjections } from "../services/playersService";

export interface WeeklyPoints {
  week: number;
  actual: number | null;
  projected: number | null;
  /** When the projection was captured. Null for weeks with an actual score. */
  capturedAt: string | null;
}

/**
 * Combines one season's actual scores with the projections for its remaining
 * weeks. An actual score replaces that week's projection. Leagues can score
 * the same game differently, so a player's scores for one week are averaged.
 * Weeks in between with neither are included as empty.
 */
export function buildWeeklyPoints(
  gameLog: Pick<GameLogEntry, "year" | "week" | "actualPoints">[],
  projections: Pick<PlayerProjections, "season" | "weeks"> | null
): { season: number | null; weeks: WeeklyPoints[] } {
  const season = projections?.season
    ? Number(projections.season)
    : gameLog.reduce<number | null>((max, g) => Math.max(max ?? g.year, g.year), null);

  const scores = new Map<number, number[]>();
  for (const game of gameLog) {
    if (game.year !== season) continue;
    scores.set(game.week, [...(scores.get(game.week) ?? []), game.actualPoints]);
  }

  const projected = new Map((projections?.weeks ?? []).map((p) => [p.week, p]));
  const known = [...scores.keys(), ...projected.keys()];
  if (known.length === 0) return { season, weeks: [] };

  const weeks: WeeklyPoints[] = [];
  for (let week = Math.min(...known); week <= Math.max(...known); week++) {
    const points = scores.get(week);
    const projection = points ? undefined : projected.get(week);
    weeks.push({
      week,
      actual: points ? points.reduce((sum, p) => sum + p, 0) / points.length : null,
      projected: projection?.projectedPoints ?? null,
      capturedAt: projection?.capturedAt ?? null,
    });
  }
  return { season, weeks };
}
