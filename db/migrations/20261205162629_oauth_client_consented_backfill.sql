-- migrate:up
-- One-time backfill for #3235: a client that already holds a token or an
-- outstanding code was consented to before consented_at existed, so it is
-- marked consented and the cap and expiry leave it alone.
UPDATE oauth_client c SET consented_at = now()
WHERE c.consented_at IS NULL
    AND (EXISTS (SELECT 1 FROM credential WHERE oauth_client_id = c.id)
        OR EXISTS (SELECT 1 FROM oauth_code WHERE client_id = c.id));

-- migrate:down
-- Nothing to undo: the schema migration's down drops the column.
