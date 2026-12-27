export interface ScheduleGame {
  id: number;
  year: number;
  week: number;
  homeTeamESPNID: number;
  awayTeamESPNID: number;
  homeTeamName: string;
  awayTeamName: string;
  homeScore: number;
  awayScore: number;
  completed: boolean;
  isPlayoff: boolean;
  playoffGameType?: string;
}

export interface TeamRecord {
  wins: number;
  losses: number;
  ties: number;
}

export interface ScheduleWeek<G extends ScheduleGame> {
  week: number;
  label: string;
  games: G[];
}

// Regular-season W-L-T for every team in a season, from completed games only,
// matching the record ESPN prints next to each team on its schedule page.
export function computeSeasonRecords(
  games: ScheduleGame[],
  year: number,
): Map<number, TeamRecord> {
  const records = new Map<number, TeamRecord>();
  const get = (id: number) => {
    let r = records.get(id);
    if (!r) {
      r = { wins: 0, losses: 0, ties: 0 };
      records.set(id, r);
    }
    return r;
  };

  for (const g of games) {
    if (g.year !== year || !g.completed || g.isPlayoff) continue;
    const home = get(g.homeTeamESPNID);
    const away = get(g.awayTeamESPNID);
    if (g.homeScore > g.awayScore) {
      home.wins++;
      away.losses++;
    } else if (g.awayScore > g.homeScore) {
      away.wins++;
      home.losses++;
    } else {
      home.ties++;
      away.ties++;
    }
  }
  return records;
}

// One block per week of the season, in week order. With teamId set, only that
// team's games are kept and weeks it did not play are dropped.
export function groupScheduleByWeek<G extends ScheduleGame>(
  games: G[],
  year: number,
  teamId: number | null,
): ScheduleWeek<G>[] {
  const seasonGames = games.filter((g) => g.year === year);
  const playoffWeeks = seasonGames.filter((g) => g.isPlayoff).map((g) => g.week);
  const playoffStart = playoffWeeks.length ? Math.min(...playoffWeeks) : null;

  const byWeek = new Map<number, G[]>();
  for (const g of seasonGames) {
    if (teamId !== null && g.homeTeamESPNID !== teamId && g.awayTeamESPNID !== teamId) {
      continue;
    }
    const list = byWeek.get(g.week) ?? [];
    list.push(g);
    byWeek.set(g.week, list);
  }

  return Array.from(byWeek.entries())
    .sort(([a], [b]) => a - b)
    .map(([week, weekGames]) => {
      let label = `Week ${week}`;
      if (weekGames.some((g) => g.playoffGameType === "CHAMPIONSHIP")) {
        label = "Championship";
      } else if (playoffStart !== null && week >= playoffStart) {
        label = `Playoffs Round ${week - playoffStart + 1}`;
      }
      return { week, label, games: weekGames };
    });
}
