-- +goose Up
-- Invite-only sign-up (Phase 5 step 2). A code is created on the server with
-- "gateway invite create", is good for one sign-up, and expires. Only a
-- SHA-256 hash of the code is stored, so a copy of the database does not give
-- away the codes that are still open. used_by is checked at commit, so
-- sign-up can redeem the code first and create the coach after it, in one
-- transaction.
CREATE TABLE invite_codes (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code_hash BYTEA NOT NULL UNIQUE,
    hint VARCHAR(8) NOT NULL, -- last characters of the code, to tell codes apart in a list
    note VARCHAR(120) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    used_at TIMESTAMPTZ,
    used_by UUID REFERENCES coaches(id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED
);

CREATE INDEX idx_invite_codes_created ON invite_codes(created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS invite_codes;
