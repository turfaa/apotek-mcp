-- IDs of JWTs clients have presented (request objects, client assertions,
-- DPoP proofs), so a replayed JWT is refused on every replica. Hashed: the
-- ID is not secret, but nothing needs it back.
CREATE TABLE used_jtis (
    jti_hash   BYTEA PRIMARY KEY,
    expires_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX used_jtis_expires_at ON used_jtis (expires_at);
