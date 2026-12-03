-- +goose Up
-- Lent key (Phase 5 step 5): plans a coach without a key of their own has
-- built on the server's key, per calendar month (UTC). One row per coach and
-- month; the cap is checked and the count raised in one statement.
CREATE TABLE lent_key_usage (
    coach_id UUID NOT NULL REFERENCES coaches(id) ON DELETE CASCADE,
    month DATE NOT NULL, -- first day of the month, UTC
    plans INTEGER NOT NULL CHECK (plans >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (coach_id, month)
);

-- +goose Down
DROP TABLE IF EXISTS lent_key_usage;
