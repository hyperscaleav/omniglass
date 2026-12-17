-- migrate:up

-- #3739: a log line can come through another component, as a metric, a property
-- and an event can. observed_by_id is the component that reported it (a
-- service); component_id stays the component the line is about. Null for a
-- line the component reported itself, which is nearly every line, so the add
-- rewrites nothing. No foreign key: a deleted service's lines keep its id as
-- history, as the value tables do.
ALTER TABLE public.log_line ADD COLUMN IF NOT EXISTS observed_by_id uuid;

-- The service's page lists the lines it reported for others, newest first.
-- Partial on the lines that name a service, so a line a component reported
-- itself pays nothing for it.
CREATE INDEX IF NOT EXISTS log_line_observed_by_arrival_idx
    ON public.log_line (observed_by_id, (coalesce(received_at, ts)) DESC)
    WHERE observed_by_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.log_line_observed_by_arrival_idx;
ALTER TABLE public.log_line DROP COLUMN IF EXISTS observed_by_id;
