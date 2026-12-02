-- +goose Up

-- Every version of each team's week as stored in nfl_kickoffs / nfl_team_byes,
-- so a lookup can return the schedule as it stood at a past time. A row is
-- added only when a team's stored game or bye changes. espn_* and nflverse_*
-- keep what each feed said when the row was written, including when they
-- disagreed and the game stayed unconfirmed, and *_game_id each feed's own ID.
CREATE TABLE nfl_schedule_revisions (
    id                 BIGSERIAL   PRIMARY KEY,
    season             TEXT        NOT NULL,
    week               INT         NOT NULL,
    team               TEXT        NOT NULL,
    is_bye             BOOLEAN     NOT NULL,
    opponent           TEXT        NOT NULL DEFAULT '',
    kickoff_at         TIMESTAMPTZ,
    verified           BOOLEAN     NOT NULL,
    source             TEXT        NOT NULL,
    espn_kickoff_at    TIMESTAMPTZ,
    espn_time_valid    BOOLEAN,
    nflverse_kickoff_at TIMESTAMPTZ,
    nflverse_sha       TEXT        NOT NULL DEFAULT '',
    espn_game_id       TEXT        NOT NULL DEFAULT '',
    nflverse_game_id   TEXT        NOT NULL DEFAULT '',
    sleeper_game_id    TEXT        NOT NULL DEFAULT '',
    -- When the oldest feed behind the row was read (null for hand-loaded
    -- rows), and when the row took effect in nfl_kickoffs / nfl_team_byes.
    feeds_read_at      TIMESTAMPTZ,
    observed_at        TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_nfl_schedule_revisions_lookup
    ON nfl_schedule_revisions (season, week, team, observed_at DESC);

-- Weeks loaded by hand before this migration become their first revision.
INSERT INTO nfl_schedule_revisions (season, week, team, is_bye, opponent, kickoff_at, verified, source, observed_at)
SELECT season, week, team, FALSE, opponent, kickoff_at, verified, source, updated_at FROM nfl_kickoffs;

INSERT INTO nfl_schedule_revisions (season, week, team, is_bye, verified, source, observed_at)
SELECT season, week, team, TRUE, TRUE, source, updated_at FROM nfl_team_byes;

-- +goose Down

DROP TABLE nfl_schedule_revisions;
