-- +goose Up

-- One bulk /v1/players/nfl fetch per UTC day, shared by scheduled and manual
-- runs. fetched_at is set once the response arrives.
CREATE TABLE sleeper_bulk_fetches (
    fetch_date  TEXT        PRIMARY KEY,
    run_id      TEXT        NOT NULL,
    claimed_at  TIMESTAMPTZ NOT NULL,
    fetched_at  TIMESTAMPTZ
);

-- 035 created sleeper_player_status_observations for projection captures only.
-- Replace it with one table for both sources, keeping its rows.
ALTER TABLE sleeper_player_status_observations RENAME TO sleeper_player_status_observations_035;

-- One row per status capture. For projection captures, capture_id is
-- sleeper_projection_captures.capture_key. There is no foreign key because
-- pruning a projection capture must not delete status history.
CREATE TABLE sleeper_status_captures (
    capture_id        TEXT        PRIMARY KEY,
    source            TEXT        NOT NULL,
    observed_season   TEXT,
    observed_week     INT,
    observed_at       TIMESTAMPTZ NOT NULL,
    observation_count INT         NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_sleeper_status_captures_source_observed
    ON sleeper_status_captures (source, observed_at DESC);

-- What Sleeper reported for a player at observed_at. NULL injury_status means
-- Sleeper supplied no designation, never "healthy". applicability stays
-- 'unknown' unless verified evidence ties the designation to a game or week.
CREATE TABLE sleeper_player_status_observations (
    capture_id         TEXT        NOT NULL REFERENCES sleeper_status_captures (capture_id) ON DELETE CASCADE,
    sleeper_player_id  TEXT        NOT NULL,
    source             TEXT        NOT NULL,
    observed_season    TEXT,
    observed_week      INT,
    observed_at        TIMESTAMPTZ NOT NULL,
    nfl_team           TEXT,
    roster_status      TEXT,
    injury_status      TEXT,
    injury_start_date  TEXT,
    news_updated_ms    BIGINT,
    applicability      TEXT        NOT NULL DEFAULT 'unknown',
    applicable_game_id TEXT,
    applicable_week    INT,
    CONSTRAINT sleeper_player_status_observations_pk PRIMARY KEY (capture_id, sleeper_player_id),
    CONSTRAINT sleeper_player_status_applicability_valid
        CHECK (applicability IN ('unknown', 'game', 'week')),
    CONSTRAINT sleeper_player_status_game_applicability
        CHECK ((applicability = 'game') = (applicable_game_id IS NOT NULL)),
    CONSTRAINT sleeper_player_status_week_applicability
        CHECK ((applicability = 'week') = (applicable_week IS NOT NULL))
);

CREATE INDEX idx_sleeper_player_status_player_observed
    ON sleeper_player_status_observations (sleeper_player_id, observed_at DESC);

-- 035 stored missing values as ''.
INSERT INTO sleeper_status_captures
    (capture_id, source, observed_season, observed_week, observed_at, observation_count)
SELECT c.capture_key, 'sleeper_projections', c.season, c.target_week, c.captured_at, count(*)
FROM sleeper_projection_captures c
JOIN sleeper_player_status_observations_035 o ON o.capture_id = c.id
GROUP BY c.id;

INSERT INTO sleeper_player_status_observations
    (capture_id, sleeper_player_id, source, observed_season, observed_week, observed_at,
     nfl_team, injury_status, injury_start_date, news_updated_ms)
SELECT c.capture_key, o.sleeper_player_id, 'sleeper_projections', c.season, c.target_week, c.captured_at,
       NULLIF(o.nfl_team, ''), NULLIF(o.injury_status, ''), NULLIF(o.injury_start_date, ''),
       round(extract(epoch FROM o.news_updated_at) * 1000)::bigint
FROM sleeper_player_status_observations_035 o
JOIN sleeper_projection_captures c ON c.id = o.capture_id;

DROP TABLE sleeper_player_status_observations_035;

-- +goose Down

-- Restores 035's table. Bulk captures, and projection statuses whose
-- projection capture has been pruned, have no place in it and are lost.
ALTER TABLE sleeper_player_status_observations RENAME TO sleeper_player_status_observations_036;

CREATE TABLE sleeper_player_status_observations (
    capture_id         BIGINT      NOT NULL REFERENCES sleeper_projection_captures(id) ON DELETE CASCADE,
    sleeper_player_id  TEXT        NOT NULL,
    observed_at        TIMESTAMPTZ NOT NULL,
    source             TEXT        NOT NULL,
    nfl_team           TEXT        NOT NULL DEFAULT '',
    injury_status      TEXT        NOT NULL DEFAULT '',
    injury_start_date  TEXT        NOT NULL DEFAULT '',
    news_updated_at    TIMESTAMPTZ,
    PRIMARY KEY (capture_id, sleeper_player_id)
);

CREATE INDEX idx_sleeper_player_status_observations_player ON sleeper_player_status_observations (sleeper_player_id, observed_at DESC);

INSERT INTO sleeper_player_status_observations
    (capture_id, sleeper_player_id, observed_at, source,
     nfl_team, injury_status, injury_start_date, news_updated_at)
SELECT c.id, o.sleeper_player_id, o.observed_at, 'sleeper',
       COALESCE(o.nfl_team, ''), COALESCE(o.injury_status, ''), COALESCE(o.injury_start_date, ''),
       to_timestamp(o.news_updated_ms / 1000.0)
FROM sleeper_player_status_observations_036 o
JOIN sleeper_projection_captures c ON c.capture_key = o.capture_id;

DROP TABLE sleeper_player_status_observations_036;
DROP TABLE sleeper_status_captures;
DROP TABLE sleeper_bulk_fetches;
