-- Connect requests in progress: one OAuth authorization request each, from
-- the moment a client opens /authorize until the admin decides on the
-- dashboard's connect page. Single use; expire after 10 minutes.
CREATE TABLE oauth_requests (
    id          TEXT PRIMARY KEY,
    client_id   TEXT NOT NULL,
    -- pending until the flow completes, then done or failed. Only pending
    -- requests can be loaded, so a finished request can't be replayed.
    status      TEXT NOT NULL DEFAULT 'pending',
    -- approved or refused by the admin, empty while undecided.
    decision          TEXT NOT NULL DEFAULT '',
    decided_by_email  TEXT NOT NULL DEFAULT '',
    decided_by_name   TEXT NOT NULL DEFAULT '',
    -- The scopes the admin granted: apotek.read, plus apotek.write for
    -- "Baca dan ubah".
    granted_scopes    TEXT NOT NULL DEFAULT '',
    decided_at        TIMESTAMPTZ,
    -- SHA-256 of the one-time secret given to the approving admin's browser
    -- with the decision. Only that browser can finish the request.
    completion_hash   BYTEA,
    -- The library's session (goidc.AuthnSession) as JSON.
    session     JSONB NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL
);

CREATE INDEX oauth_requests_expires_at_idx ON oauth_requests (expires_at);

-- An assistant connected by an admin: one OAuth grant.
CREATE TABLE connections (
    id            TEXT PRIMARY KEY,
    client_id     TEXT NOT NULL,
    client_name   TEXT NOT NULL DEFAULT '',
    admin_email   TEXT NOT NULL,
    admin_name    TEXT NOT NULL DEFAULT '',
    scopes        TEXT NOT NULL,
    -- The library's grant (goidc.Grant) as JSON, without its authorization
    -- code or refresh token: those are kept only as hashes, in tokens.
    grant_data    JSONB NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at  TIMESTAMPTZ,
    ended_at      TIMESTAMPTZ,
    -- Why it ended: disconnected (Putuskan), refresh_token_reused,
    -- auth_code_reused, expired.
    end_reason    TEXT NOT NULL DEFAULT '',
    ended_by      TEXT NOT NULL DEFAULT ''
);

CREATE INDEX connections_admin_email_idx ON connections (admin_email);

-- Authorization codes, refresh tokens and access tokens, by SHA-256 hash only.
CREATE TABLE tokens (
    hash           BYTEA PRIMARY KEY,
    kind           TEXT NOT NULL CHECK (kind IN ('auth_code', 'refresh_token', 'access_token')),
    connection_id  TEXT NOT NULL REFERENCES connections (id) ON DELETE CASCADE,
    -- Access tokens only: the library's token (goidc.Token) as JSON, without
    -- its value.
    token_data     JSONB,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at     TIMESTAMPTZ,
    -- Set when a refresh token is rotated or an authorization code redeemed.
    -- Presenting a used one again ends the connection.
    used_at        TIMESTAMPTZ
);

CREATE INDEX tokens_connection_id_idx ON tokens (connection_id);
CREATE INDEX tokens_expires_at_idx ON tokens (expires_at);

-- Every tool call (FR-13). Also counts calls for the rate limit (NFR-2).
CREATE TABLE tool_calls (
    id             BIGSERIAL PRIMARY KEY,
    called_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    connection_id  TEXT NOT NULL REFERENCES connections (id) ON DELETE CASCADE,
    admin_email    TEXT NOT NULL,
    client_id      TEXT NOT NULL,
    tool           TEXT NOT NULL,
    -- read or write: reads are kept 90 days, writes 1 year.
    kind           TEXT NOT NULL CHECK (kind IN ('read', 'write')),
    -- Whether the tool reads Vmedis live, which has its own, lower limit.
    live           BOOLEAN NOT NULL DEFAULT FALSE,
    -- The inputs, with long digit runs (account numbers) masked. Results are
    -- never stored.
    inputs         JSONB NOT NULL,
    -- ok, error, refused or rate_limited.
    outcome        TEXT NOT NULL,
    message        TEXT NOT NULL DEFAULT '',
    duration_ms    INTEGER NOT NULL DEFAULT 0,
    trace_id       TEXT NOT NULL DEFAULT ''
);

CREATE INDEX tool_calls_connection_called_at_idx ON tool_calls (connection_id, called_at);
CREATE INDEX tool_calls_called_at_idx ON tool_calls (called_at);
