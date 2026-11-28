# Sleeper projection capture

The worker captures Sleeper's weekly player projections (`/projections/nfl/{season}/{week}`) with the UTC time each pull was taken, so replay can use only forecasts that existed before kickoff. Captures run on the `sleeper-projections` task queue and write to the main database.

## Before deploying

Apply migration 035 to the **main** database before merging to `main`. The worker host deploys `main` automatically, and at startup the worker migrates only the archive database. Without 035, the sweep, pregame captures, manual captures and `cmd/kickoffs` all fail on missing tables.

```bash
cd backend
DATABASE_URL=... make migrate
DATABASE_URL=... make migrate-status   # 035_sleeper_projection_captures.sql must show as applied
```

Once the worker is running the new build, load the current week's schedule (below). Until then, no pregame capture runs.

## What runs

| Schedule | Workflow | When |
| --- | --- | --- |
| `sleeper-projections-daily-sweep-schedule` | `ProjectionDailySweep` | 10:00 UTC daily |
| `sleeper-projections-pregame-schedule` | `ProjectionPregameCapture` | every 5 minutes |

`ProjectionDailySweep` captures the current week and every later week through Week 18. It skips a week once its slate is complete and the final kickoff has passed, even if Sleeper still reports that week as current. It also logs the age of the last capture, prunes old captures and reports missed windows in the current and previous week. A window is missed unless, for every game and every configured company, a replay-eligible capture taken within two hours before kickoff holds at least one projection. A failed week does not stop the sweep, but the workflow fails at the end and its error details carry the full report.

`ProjectionPregameCapture` captures every window that is due. A window is due from 60 minutes before its confirmed kickoff until kickoff, as long as one of its games has no replay-eligible capture from that hour. Kickoffs fall on five-minute marks, so the first attempt is 60 minutes before kickoff. Failed or partial captures are retried on the next run. If the slate is incomplete, nothing can become eligible, so the window is captured on every run until kickoff; those captures are not replay-eligible and are pruned.

No run waits for a kickoff. The worker host pins each execution to its build and stops the old build on deploy, so a workflow sleeping toward kickoff would be stranded (see [worker versioning](worker-versioning.md)). Each run reads what is due from the database, so a moved kickoff or a run lost to a deploy is picked up by the next run. Overlapping runs are allowed so a stranded one cannot block the next.

## Loading confirmed kickoffs

Until validated schedule revisions (#230) land, an operator loads kickoffs and byes checked against the [official NFL schedule](https://www.nfl.com/schedules/). Write one game per line, with the kickoff in RFC 3339 including the offset, and one `bye` line per team with no game:

```csv
season,week,away,home,kickoff,status
2026,13,GB,DET,2026-12-03T20:15:00-05:00,confirmed
2026,13,DAL,SEA,2026-12-06T16:25:00-05:00,confirmed
2026,13,BAL,,,bye
```

```bash
cd backend
DATABASE_URL=... go run ./cmd/kickoffs -file week13.csv
```

The example shows the format only. A week's slate is complete when each of the 32 teams has either a confirmed game or a bye. Until then, none of its captures are replay-eligible and the week is never treated as finished; the loader warns and lists the missing teams. Byes are required because neither the feed nor a list of games shows whether a game is missing.

Each season/week in the file replaces everything stored for it, so fix a moved game by editing the full week's file and loading it again. Team codes must be Sleeper's (`WAS`, `LAR`, `JAX`); the loader rejects others. Use `provisional` for times not yet confirmed. They never complete a slate or trigger a pregame capture.

## Replay eligibility

Each capture records a `week_phase`:

- `pregame`: the slate is complete and no game has kicked off.
- `in_progress`: the slate is complete and some games have kicked off.
- `future`: a later week without a complete slate. `replay_eligible` stays null.
- `unverified`: the current or a past week without a complete slate. Not replay-eligible; `replay_note` lists the missing teams.

`sleeper_projection_capture_games` records each game ID in the response. With a complete slate, a game is replay-eligible only if its kickoff follows capture time and its ID matches exactly one confirmed matchup:

- Every row with that ID must name a team, and the teams and opponents named must be exactly the two in the matchup. Sleeper leaves `opponent` blank on metadata-only rows, so blank opponents are ignored.
- The stored rows for both teams must be confirmed, name each other and have the same kickoff.
- No other ID in the response may match the same matchup.

IDs that fail these checks have no recorded kickoff or teams. If the slate is complete, `replay_note` lists them. A capture is replay-eligible if at least one of its games is.

`models.ReplayProjections(db, season, week, company, asOf)` returns one provider's rows. The company is required. For each game, it uses the latest capture before `asOf` in which the game is replay-eligible and that company has a projection. Thursday's forecast therefore stays available after Sunday's captures.

A player missing from a capture has no row; a present row with no projection (only `adp_*` fields) is stored with `row_kind = 'metadata_only'`; an explicit projected 0 stays 0 rather than null.

Current-week captures also write `sleeper_player_status_observations` (NFL team, `injury_status`, `injury_start_date`, `news_updated`) under the same capture ID and observation time, for #231. If a row includes a nested `player.player_id` (the live feed currently omits it), it must match the outer ID or the whole response is rejected.

## Manual capture

Manual runs go through Temporal, not the site's HTTP routes, and use the same cutoffs. They record a present-time observation:

```bash
temporal workflow start \
  --task-queue sleeper-projections \
  --type ProjectionManualCapture \
  --input '{"Season":"2026","Week":13}'
```

Omit the input fields to capture Sleeper's current week.

## Configuration

| Env var | Default | Meaning |
| --- | --- | --- |
| `SLEEPER_PROJECTION_COMPANIES` | `rotowire` | Comma-separated providers expected in every response. A missing one is logged and returned in the capture result. |
| `PROJECTION_RETENTION_DAYS` | `90` | Age after which captures that are not replay-eligible are pruned. Replay-eligible captures are kept. `0` disables pruning. |
