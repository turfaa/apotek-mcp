-- Writes started in the last few minutes, so the same write repeated within
-- 2 minutes returns the first result instead of running again (FR-8).
-- Rows are deleted after 10 minutes: this is not the activity log.
-- Per connection: a repeat answered from another connection could show it
-- data its scopes don't allow.
CREATE TABLE recent_writes (
    id            BIGSERIAL PRIMARY KEY,
    connection_id TEXT NOT NULL REFERENCES connections (id) ON DELETE CASCADE,
    tool        TEXT NOT NULL,
    -- SHA-256 of the tool's inputs, without allowDuplicate.
    input_hash  BYTEA NOT NULL,
    started_at  TIMESTAMPTZ NOT NULL,
    -- NULL while the write runs.
    finished_at TIMESTAMPTZ,
    result      JSONB,
    UNIQUE (connection_id, tool, input_hash)
);

CREATE INDEX recent_writes_started_at_idx ON recent_writes (started_at);

-- High-risk actions waiting for, or decided by, the admin who asked for
-- them (FR-9, FR-10).
CREATE TABLE approvals (
    -- Random, unguessable: it is in the approval link.
    id            TEXT PRIMARY KEY,
    connection_id TEXT NOT NULL REFERENCES connections (id) ON DELETE CASCADE,
    client_id     TEXT NOT NULL,
    admin_email   TEXT NOT NULL,
    admin_name    TEXT NOT NULL DEFAULT '',
    tool          TEXT NOT NULL,
    -- The exact inputs: the only thing an approval can run.
    inputs        JSONB NOT NULL,
    -- What the assistant was told, e.g. the number of transfers and total.
    summary       JSONB NOT NULL,
    -- SHA-256 of the details shown for approval, when asked: approving
    -- checks them again and refuses if the data has changed.
    fingerprint   TEXT NOT NULL,
    status        TEXT NOT NULL CHECK (status IN ('pending', 'approved', 'rejected', 'expired', 'succeeded', 'failed', 'unknown')),
    created_at    TIMESTAMPTZ NOT NULL,
    expires_at    TIMESTAMPTZ NOT NULL,
    decided_at    TIMESTAMPTZ,
    decided_by    TEXT NOT NULL DEFAULT '',
    finished_at   TIMESTAMPTZ,
    -- What happened, for the admin and the assistant. Never a bank file.
    outcome       TEXT NOT NULL DEFAULT '',
    result        JSONB
);

CREATE INDEX approvals_status_idx ON approvals (status, created_at);
CREATE INDEX approvals_created_at_idx ON approvals (created_at);
