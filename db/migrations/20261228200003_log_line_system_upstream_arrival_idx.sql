-- migrate:up transaction:false

-- Whether a system holds any line of a service's, which the service's delete
-- asks, as log_line_component_upstream_arrival_idx answers for a component
-- (#3772). Built CONCURRENTLY, one statement to a file, as the system's other
-- index is. A build that fails leaves an invalid index of this name: drop it and
-- migrate again.
CREATE INDEX CONCURRENTLY IF NOT EXISTS log_line_system_upstream_arrival_idx ON public.log_line (system_id, upstream_component_id, (coalesce(received_at, ts)) DESC) WHERE system_id IS NOT NULL AND upstream_component_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.log_line_system_upstream_arrival_idx;
