-- migrate:up transaction:false

-- One system's lines, newest first (#3772). Partial, so a line about a component
-- pays nothing for it. Built CONCURRENTLY, so no landing or read of log_line
-- waits on the build. That takes no transaction and one statement to a file. A
-- build that fails leaves an invalid index of this name: drop it and migrate again.
CREATE INDEX CONCURRENTLY IF NOT EXISTS log_line_system_arrival_idx ON public.log_line (system_id, (coalesce(received_at, ts)) DESC) WHERE system_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.log_line_system_arrival_idx;
