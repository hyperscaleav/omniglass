-- migrate:up

-- When a cloud last named a bound identity (#3563, ADR-3556): one row per
-- binding the cloud has named, stamped with the server's clock by the ingest
-- batch that named it. The stamp is coalesced (a batch skips a row stamped
-- within a few seconds, or locked by another batch stamping it), so ingest
-- pays one statement per batch, never a write per sample. Kept off
-- identity_binding, whose row an operator edits, so ingest never waits on an
-- edit. The same shape as endpoint_live.
CREATE TABLE IF NOT EXISTS public.identity_binding_live (
    binding_id uuid PRIMARY KEY REFERENCES public.identity_binding(id) ON DELETE CASCADE,
    last_named_at timestamp with time zone NOT NULL
);

-- migrate:down

DROP TABLE IF EXISTS public.identity_binding_live;
