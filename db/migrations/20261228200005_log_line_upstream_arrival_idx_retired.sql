-- migrate:up transaction:false

-- The index that counted only a component's own lines is replaced by
-- log_line_upstream_subject_arrival_idx (#3772). Dropped CONCURRENTLY, so it
-- does not lock log_line.
DROP INDEX CONCURRENTLY IF EXISTS public.log_line_upstream_arrival_idx;

-- migrate:down

CREATE INDEX IF NOT EXISTS log_line_upstream_arrival_idx ON public.log_line (upstream_component_id, num_nonnulls(component_id), (coalesce(received_at, ts)) DESC) WHERE upstream_component_id IS NOT NULL;
