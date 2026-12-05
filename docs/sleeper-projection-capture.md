# Sleeper projection capture

The worker captures Sleeper's weekly player projections (`/projections/nfl/{season}/{week}`) with the UTC time each pull was taken, so replay can use only forecasts that existed before kickoff. Captures run on the `sleeper-projections` task queue and write to the main database.

## Before deploying

Apply migrations 035 and 036 to the **main** database. The worker host deploys `main` automatically, but at startup the worker migrates only the archive database. Until 035 is applied, the sweep, pregame captures, manual captures and the schedule refresh all fail on missing tables. Migration 037 adds the schedule history; until it is applied the refresh still loads kickoffs and logs that history is off.

```bash
cd backend
DATABASE_URL=... make migrate
psql "$DATABASE_URL" -c "
  SELECT to_regclass('sleeper_projection_captures') AS captures,
         to_regclass('nfl_team_byes') AS byes,
         to_regclass('sleeper_status_captures') AS status_captures,
         to_regclass('sleeper_bulk_fetches') AS bulk_fetches,
         (SELECT count(*) FROM information_schema.columns
          WHERE table_schema = current_schema()
            AND table_name = 'sleeper_projection_capture_games'
            AND column_name IN ('team_a', 'team_b')) AS matchup_columns"
```

All four table names must be non-null and `matchup_columns` must be 2. Check the tables and columns rather than `make migrate-status`: Goose tracks version numbers, not file contents, so 035 or 036 can show as applied on a database that recorded a different draft of it. If the check fails there, `make migrate` will not fix it. Rebuild the database if it is disposable; otherwise, fix its schema by hand.

Migration 036 replaces the status table from 035 with one shared by projection and bulk captures, and keeps its rows. The old and new worker builds each need their own version of that table: after 036, the old build's current-week captures fail, and before 036, the new build's current-week captures and player sync fail. Apply 036 just before deploying the new build, outside a pregame window.

Until the schedule refresh has loaded a week (below), no pregame capture runs for it.

## What runs

| Schedule | Workflow | When |
| --- | --- | --- |
| `sleeper-projections-daily-sweep-schedule` | `ProjectionDailySweep` | 10:00 UTC daily |
| `sleeper-projections-pregame-schedule` | `ProjectionPregameCapture` | every 30 minutes |
| `nfl-schedule-refresh-schedule` | `NFLScheduleRefresh` | hourly Thursday–Monday, every 6 hours Tuesday–Wednesday (UTC) |

`ProjectionDailySweep` captures the current week and every later week through Week 18. It skips a week once its slate is complete and the final kickoff has passed, even if Sleeper still reports that week as current. It also logs the age of the last capture, prunes old captures if `PROJECTION_RETENTION_DAYS` is set above 0, and reports missed windows in the current and previous week. A window is missed unless, for every game and every configured company, a replay-eligible capture taken within two hours before kickoff holds at least one projection. A failed week does not stop the sweep, but the workflow fails at the end and its error details carry the full report.

`ProjectionPregameCapture` captures every window that is due. A window is due from 60 minutes before its confirmed kickoff until kickoff, until, for every game and every configured company, a replay-eligible capture from that hour holds at least one projection. This is the missed-window rule with a shorter time limit. Runs at :00 and :30 give each window two attempts, the first between 60 and 31 minutes before kickoff. Failed or partial captures are retried on the next run. If the slate is incomplete, nothing can become eligible, so the window is captured on every run until kickoff; those captures are not replay-eligible and are kept unless pruning is on. The same happens if a configured company has no projection for a game, but those captures can be replay-eligible, and then they are kept even with pruning on. Overlapping runs can also capture the same window twice, and replay uses the later capture.

No run waits for a kickoff. The worker host pins each execution to its build and stops the old build on deploy, so a workflow sleeping toward kickoff would be stranded (see [worker versioning](worker-versioning.md)). Each run reads what is due from the database, so a moved kickoff or a run lost to a deploy is picked up by the next run. Overlapping runs are allowed so a stranded one cannot block the next.

## Loading kickoffs

`NFLScheduleRefresh` loads `nfl_kickoffs` and `nfl_team_byes` from the current week through Week 18; nobody loads them by hand. Each run reads three public feeds:

- ESPN's scoreboard (`site.api.espn.com/.../nfl/scoreboard?seasontype=2&week=N&dates=YYYY`): games, UTC kickoffs, `timeValid` (false while the NFL has not set a time, e.g. all of Week 18 until after Week 17) and the teams on bye. A response for a different season or week is rejected.
- nflverse's `data/games.csv`, fetched at the commit the GitHub API names as its latest. Times are US Eastern.
- Sleeper's `/schedule/nfl/regular/YYYY`: matchups and dates only.

Team codes are mapped to Sleeper's (ESPN `WSH`, nflverse `LA`). A row that can't be read (an unknown code, a blank time) fails only its own week; other weeks still load. A week is left as stored, and reported, unless ESPN covers each of the 32 teams exactly once and all three feeds list the same matchups (home and away may differ at neutral sites). Otherwise:

- A game is confirmed (`verified`) when ESPN marks its time valid, it is not postponed or canceled, and nflverse has the same matchup at the same kickoff. An unset time stores nflverse's candidate, unverified. A disagreement stores ESPN's time, unverified.
- ESPN's bye list becomes the week's byes, so a complete week has every team confirmed or on bye.
- A confirmed game keeps its row once its kickoff has passed and ESPN shows it in progress or final. A passed kickoff alone doesn't lock it, so a game postponed between runs still takes its new time.
- A postponed or canceled game is written unverified, so its old window stops triggering captures, and it takes its new time once both feeds agree.
- Otherwise an unverified result never replaces a confirmed game for the same matchup, and a complete week is never replaced by an incomplete one (postponed games excepted).
- Each week is read, merged and written in one transaction holding a per-week advisory lock, so overlapping runs (a manual start during a scheduled one) apply one at a time. A run whose feeds were read before those of the last applied result skips the week.
- The tables are rewritten only when a row changes; a row the feeds agree with keeps its source. Captures already taken are never rewritten; replay checks the current schedule.

The workflow fails, after loading every week it can, when a week failed its checks or the feeds disagree on a set kickoff or show a postponed game. Unset times alone are not a failure. Run it by hand with:

```bash
temporal workflow start --task-queue sleeper-projections --type NFLScheduleRefresh
```

### Schedule history

Each change to a team's stored row, or to what ESPN or nflverse said about its game, adds a row to `nfl_schedule_revisions` with both feeds' kickoffs, each feed's game ID, the nflverse commit, when the feeds were read (`feeds_read_at`) and when the row took effect (`observed_at`, after the feeds were read). Migration 037 seeds it from the weeks already loaded. `nflschedule.AsOf(db, season, week, t)` returns the week as it was stored at `t`, so a later flex does not change what was known before it.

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

`models.ReplayProjections(db, season, week, company, asOf)` returns one provider's rows. The company is required. For each game, it uses the latest capture before `asOf` in which the game is replay-eligible and that company has any row. Thursday's forecast therefore stays available after Sunday's captures.

- **Schedule changes:** stored cutoffs and eligibility are never rewritten, so they remain an audit record. Replay also checks the current schedule: both teams' rows must be confirmed, name each other and have the same kickoff, and the capture must precede that kickoff. If a kickoff moves earlier, replay falls back to the latest capture before the new time, or returns nothing for that game. If a game is removed or becomes provisional, it drops out of replay until it is confirmed again. If a kickoff moves later, captures already judged ineligible stay ineligible. Always use `ReplayProjections`; the stored `replay_eligible` flag alone misses these changes.
- **Metadata-only:** a metadata-only row means the company had no projection, so it clears that player's older forecast, even if every row for the game is metadata-only. Replay returns these rows with `row_kind = 'metadata_only'` and null points.
- **Absent:** if a company has no rows for a game, replay falls back to its previous capture of that game. If it has some, players missing from that capture are missing from replay.

A player missing from a capture has no row; a present row with no projection (only `adp_*` fields) is stored with `row_kind = 'metadata_only'`; an explicit projected 0 stays 0 rather than null.

Current-week captures also write `sleeper_player_status_observations` (NFL team, `status`, `injury_status`, `injury_start_date`, `news_updated`) in the same transaction, using the writer shared with the bulk player sync. Their `capture_id` is the projection capture's `capture_key`, and both use the same observation time. If the status write fails, the projections roll back and the capture is reported as failed. A null `injury_status` means Sleeper gave no designation, not that the player is healthy. Pruning keeps status rows, because they cannot be collected again and `playerstatus.AsOf` reads them. If a row includes a nested `player.player_id` (the live feed currently omits it), it must match the outer ID or the whole response is rejected.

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
| `PROJECTION_RETENTION_DAYS` | `0` | `0` keeps every capture. If set higher, captures that are not replay-eligible, which include most future-week captures, are pruned after that many days. Replay-eligible captures are always kept. |
