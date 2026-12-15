-- +goose Up
ALTER TABLE contests ADD COLUMN IF NOT EXISTS results_visible_at TIMESTAMPTZ;

UPDATE contests SET results_visible_at = LEAST(
    results_revealed_at,
    end_time + make_interval(mins => auto_reveal_minutes))
WHERE freeze_minutes > 0;

-- +goose Down
ALTER TABLE contests DROP COLUMN IF EXISTS results_visible_at;
