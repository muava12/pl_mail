-- Minimal rows the Go server needs to answer a JMAP session (#39 proof).
--
-- server/cmd/plmail/main.go:buildMux calls store.AccountsList, so one account
-- row must exist or the process exits. handleSession then needs a token that
-- store.AuthAppPassword can match: api_token.token_hash holds the SHA-256 hex
-- of the app password, joined to "user" on usr_id, and the Basic-auth username
-- must equal that user's email.
--
-- The hash is passed in as :token_hash, computed on the box from a password
-- generated on the box. The password itself is never written here and never
-- printed.
--
-- Idempotent: re-running changes nothing.

INSERT INTO "user" (id, email, roles, password, name_first, name_last, created_at, updated_at)
VALUES (1, 'ops@plmail.test', '[]'::json, 'x', 'Ops', 'T39', now(), now())
ON CONFLICT (id) DO NOTHING;

INSERT INTO account (id, username, email, auth_type, usr_id, is_primary, graph_delta_links, created_at, updated_at)
VALUES (1, 'ops@plmail.test', 'ops@plmail.test', 'password', 1, true, '{}'::json, now(), now())
ON CONFLICT (id) DO NOTHING;

INSERT INTO api_token (id, name, token_hash, hint, usr_id, created_at, updated_at)
VALUES (1, 't39-proof', :'token_hash', 't39', 1, now(), now())
ON CONFLICT (id) DO UPDATE SET token_hash = EXCLUDED.token_hash, revoked_at = NULL;
