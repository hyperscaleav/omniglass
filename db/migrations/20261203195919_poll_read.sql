-- migrate:up

-- When each poll last completed a read (#3091): one row per task (a task is
-- one poll, or the reachability probe, of one endpoint, which belongs to one
-- component), stamped with the server's clock when a batch lands a run the
-- outpost marked complete. A run that faulted, or delivered only part of what
-- it reads, stamps nothing, so a property the poll emits reads stale. The
-- property lane is transition-only, so a value's own row says when it
-- changed; this says when it was last seen. Coalesced like endpoint_live (a
-- batch skips a row stamped within a few seconds, or locked by another batch
-- stamping it), so the hot path pays one statement per batch and at most one
-- row write per poll run, never one per value.
CREATE TABLE IF NOT EXISTS public.poll_read (
    task_id text PRIMARY KEY REFERENCES public.task(id) ON DELETE CASCADE,
    read_at timestamp with time zone NOT NULL
);

-- migrate:down

DROP TABLE IF EXISTS public.poll_read;
