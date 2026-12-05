-- migrate:up
-- fms-be only (decision D-P4-1). Login sessions of the control room (cookie fms_session) and the tablet (cookie
-- fms_tablet), also sent as Authorization: Bearer by Android. The old backend kept them in sealed iron-session cookies;
-- here the cookie holds a random token and only its SHA-256 is stored, so a session can be revoked.
-- No foreign keys on purpose: the old cookie outlived a deleted user or a reseeded operator_session too, and the
-- checks at request time (app_user active, operator_session open) decide validity like the old code.
CREATE TABLE auth_session (
  token_hash          bytea PRIMARY KEY,
  kind                text NOT NULL CHECK (kind IN ('control', 'tablet')),
  user_id             text,
  unit_id             text,
  operator_id         text,
  operator_session_id bigint,
  created_at          timestamptz NOT NULL DEFAULT now(),
  expires_at          timestamptz NOT NULL,
  revoked_at          timestamptz
);

-- migrate:down
DROP TABLE auth_session;
