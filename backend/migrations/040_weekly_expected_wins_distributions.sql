-- +goose Up

-- Both arrays come from the joint season simulation through this week:
-- win_distribution[w] is P(w wins) and place_distribution[p] is P(place p+1).
-- Rows written before this migration stay NULL until expected wins are rerun.
ALTER TABLE weekly_expected_wins
    ADD COLUMN win_distribution JSONB,
    ADD COLUMN place_distribution JSONB;

-- +goose Down

ALTER TABLE weekly_expected_wins
    DROP COLUMN win_distribution,
    DROP COLUMN place_distribution;
