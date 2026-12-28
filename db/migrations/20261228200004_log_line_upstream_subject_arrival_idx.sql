-- migrate:up transaction:false

-- A service's lines about something (1) apart from those about a record linked
-- to nothing (0), where something is now a component or a system, as the event
-- lane has it (#3772). It takes a new name and is built CONCURRENTLY beside
-- log_line_upstream_arrival_idx, which the next migration drops, so reads have
-- an index the whole time. A build that fails leaves an invalid index of this
-- name: drop it and migrate again.
CREATE INDEX CONCURRENTLY IF NOT EXISTS log_line_upstream_subject_arrival_idx ON public.log_line (upstream_component_id, num_nonnulls(component_id, system_id), (coalesce(received_at, ts)) DESC) WHERE upstream_component_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.log_line_upstream_subject_arrival_idx;
