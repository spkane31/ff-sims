-- +goose Up

-- slot_counts maps ESPN lineup slot IDs (JSON string keys) to counts.
-- scoring_items retains ESPN scoringSettings.scoringItems, including pointsOverrides.
-- rosters is an array of {team_id, players}, with internal team IDs and
-- {espn_id, lineup_slot_id, eligible_slot_ids} for each roster member.
CREATE TABLE espn_roster_snapshots (
    league_id           BIGINT NOT NULL REFERENCES leagues (id),
    season              INTEGER NOT NULL,
    capture_key         TEXT NOT NULL,
    captured_at         TIMESTAMPTZ NOT NULL,
    final_scoring_week  INTEGER NOT NULL,
    trade_deadline_at   TIMESTAMPTZ,
    slot_counts         JSONB NOT NULL,
    scoring_items       JSONB NOT NULL,
    rosters             JSONB NOT NULL,
    PRIMARY KEY (league_id, season, capture_key)
);

CREATE INDEX idx_espn_roster_snapshots_latest
    ON espn_roster_snapshots (league_id, season, captured_at DESC, capture_key DESC);

-- +goose Down

DROP TABLE espn_roster_snapshots;
