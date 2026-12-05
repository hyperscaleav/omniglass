-- migrate:up
-- Anonymous client registration is bounded (#3235). consented_at is when a
-- person first approved the client, null for a client nobody has consented
-- to. Only those are capped and expire; a consented client is kept. The
-- partial index orders them by age, the order the cap removes them in.
ALTER TABLE oauth_client ADD COLUMN IF NOT EXISTS consented_at timestamptz;
CREATE INDEX IF NOT EXISTS oauth_client_unconsented_idx ON oauth_client ((coalesce(fetched_at, created_at))) WHERE consented_at IS NULL;

-- migrate:down
DROP INDEX IF EXISTS oauth_client_unconsented_idx;
ALTER TABLE oauth_client DROP COLUMN IF EXISTS consented_at;
