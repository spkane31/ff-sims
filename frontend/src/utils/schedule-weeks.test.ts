import assert from "node:assert/strict";
import test from "node:test";
// Node's test runner requires the TypeScript extension at runtime.
// @ts-expect-error TypeScript source imports are not enabled for production code.
import { groupScheduleByWeek, computeSeasonRecords } from "./schedule-weeks.ts";

type Game = Parameters<typeof groupScheduleByWeek>[0][number];

function game(overrides: Partial<Game>): Game {
  return {
    id: 1,
    year: 2025,
    week: 1,
    homeTeamESPNID: 1,
    awayTeamESPNID: 2,
    homeTeamName: "Home",
    awayTeamName: "Away",
    homeScore: 0,
    awayScore: 0,
    completed: true,
    isPlayoff: false,
    playoffGameType: "REGULAR",
    ...overrides,
  };
}

const games: Game[] = [
  game({ id: 1, week: 1, homeTeamESPNID: 1, awayTeamESPNID: 2, homeScore: 100, awayScore: 90 }),
  game({ id: 2, week: 1, homeTeamESPNID: 3, awayTeamESPNID: 4, homeScore: 80, awayScore: 80 }),
  game({ id: 3, week: 2, homeTeamESPNID: 2, awayTeamESPNID: 3, homeScore: 70, awayScore: 110 }),
  game({ id: 4, week: 2, homeTeamESPNID: 4, awayTeamESPNID: 1, homeScore: 0, awayScore: 0, completed: false }),
  game({ id: 5, week: 3, homeTeamESPNID: 1, awayTeamESPNID: 3, homeScore: 120, awayScore: 60, isPlayoff: true, playoffGameType: "PLAYOFF" }),
  game({ id: 6, week: 4, homeTeamESPNID: 1, awayTeamESPNID: 2, homeScore: 130, awayScore: 99, isPlayoff: true, playoffGameType: "CHAMPIONSHIP" }),
  game({ id: 7, year: 2024, week: 1, homeTeamESPNID: 1, awayTeamESPNID: 2, homeScore: 50, awayScore: 60 }),
];

test("records count only completed regular-season games of the year", () => {
  const records = computeSeasonRecords(games, 2025);
  assert.deepEqual(records.get(1), { wins: 1, losses: 0, ties: 0 });
  assert.deepEqual(records.get(2), { wins: 0, losses: 2, ties: 0 });
  assert.deepEqual(records.get(3), { wins: 1, losses: 0, ties: 1 });
  assert.deepEqual(records.get(4), { wins: 0, losses: 0, ties: 1 });
});

test("groups a season into ordered week blocks with playoff labels", () => {
  const weeks = groupScheduleByWeek(games, 2025, null);
  assert.deepEqual(
    weeks.map((w: { week: number; label: string; games: Game[] }) => [w.week, w.label, w.games.map((g) => g.id)]),
    [
      [1, "Week 1", [1, 2]],
      [2, "Week 2", [3, 4]],
      [3, "Playoffs Round 1", [5]],
      [4, "Championship", [6]],
    ],
  );
});

test("team filter keeps only that team's games and drops empty weeks", () => {
  const weeks = groupScheduleByWeek(games, 2025, 4);
  assert.deepEqual(
    weeks.map((w: { week: number; games: Game[] }) => [w.week, w.games.map((g) => g.id)]),
    [
      [1, [2]],
      [2, [4]],
    ],
  );
});
