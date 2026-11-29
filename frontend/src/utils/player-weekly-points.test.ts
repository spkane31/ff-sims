import assert from "node:assert/strict";
import test from "node:test";
import { buildWeeklyPoints } from "./player-weekly-points";

const projections = {
  season: "2026",
  weeks: [
    { week: 12, projectedPoints: 15, capturedAt: "2026-11-30T10:00:00Z" },
    { week: 13, projectedPoints: 16.5, capturedAt: "2026-11-30T10:01:00Z" },
    { week: 14, projectedPoints: null, capturedAt: "2026-11-30T10:02:00Z" },
  ],
};

test("an actual score replaces that week's projection, and gaps become empty weeks", () => {
  const result = buildWeeklyPoints(
    [
      { year: 2026, week: 12, actualPoints: 0 },
      { year: 2026, week: 10, actualPoints: 9 },
      { year: 2025, week: 13, actualPoints: 40 },
    ],
    projections
  );
  assert.deepEqual(result, {
    season: 2026,
    weeks: [
      { week: 10, actual: 9, projected: null, capturedAt: null },
      { week: 11, actual: null, projected: null, capturedAt: null },
      { week: 12, actual: 0, projected: null, capturedAt: null },
      { week: 13, actual: null, projected: 16.5, capturedAt: "2026-11-30T10:01:00Z" },
      { week: 14, actual: null, projected: null, capturedAt: "2026-11-30T10:02:00Z" },
    ],
  });
});

test("scores from several leagues in one week are averaged", () => {
  const result = buildWeeklyPoints(
    [
      { year: 2026, week: 1, actualPoints: 10 },
      { year: 2026, week: 1, actualPoints: 14 },
    ],
    projections
  );
  assert.equal(result.weeks[0].actual, 12);
});

test("without projections it uses the latest season in the game log", () => {
  const result = buildWeeklyPoints(
    [
      { year: 2024, week: 1, actualPoints: 5 },
      { year: 2025, week: 3, actualPoints: 7 },
    ],
    { season: "", weeks: [] }
  );
  assert.equal(result.season, 2025);
  assert.deepEqual(result.weeks.map((w) => w.week), [3]);
  assert.deepEqual(buildWeeklyPoints([], null), { season: null, weeks: [] });
});
