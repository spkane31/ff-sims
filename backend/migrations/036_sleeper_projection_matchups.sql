-- +goose Up

-- 035 was also pushed with these objects included. IF NOT EXISTS lets this
-- migration produce the same schema whichever version a database recorded.

-- Teams confirmed to have no game in a week. A week's slate is complete only
-- when every NFL team has a verified game or a bye.
CREATE TABLE IF NOT EXISTS nfl_team_byes (
    season      TEXT        NOT NULL,
    week        INT         NOT NULL,
    team        TEXT        NOT NULL,
    source      TEXT        NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (season, week, team)
);

-- The matched teams in alphabetical order, set only when the game ID matches
-- one verified matchup. Replay joins them to nfl_kickoffs, so games captured
-- before these columns existed are never replayed.
ALTER TABLE sleeper_projection_capture_games
    ADD COLUMN IF NOT EXISTS team_a TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS team_b TEXT NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE sleeper_projection_capture_games
    DROP COLUMN IF EXISTS team_a,
    DROP COLUMN IF EXISTS team_b;

DROP TABLE IF EXISTS nfl_team_byes;
