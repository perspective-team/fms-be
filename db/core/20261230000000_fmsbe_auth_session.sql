-- migrate:up
-- fms-be only: control room sessions. The old web sealed the account and a password stamp in the cookie; here the cookie
-- holds a random token and this row holds the rest. `password_stamp` is the stamp of the password hash at login: a
-- changed or reset password ends every session of the account. Tablet sessions stay in the schema of their site.
CREATE TABLE core.auth_session (
  token_hash     bytea PRIMARY KEY CHECK (octet_length(token_hash) = 32),
  account_id     text NOT NULL REFERENCES core.account(id) ON DELETE CASCADE,
  password_stamp text NOT NULL,
  created_at     timestamptz NOT NULL DEFAULT now(),
  renewed_at     timestamptz NOT NULL DEFAULT now(),
  expires_at     timestamptz NOT NULL,
  revoked_at     timestamptz
);
CREATE INDEX auth_session_expires_idx ON core.auth_session (expires_at);
CREATE INDEX auth_session_account_idx ON core.auth_session (account_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON core.auth_session TO fms_core;

-- migrate:down
DROP TABLE core.auth_session;
