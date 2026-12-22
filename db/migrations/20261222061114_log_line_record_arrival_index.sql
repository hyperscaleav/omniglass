-- migrate:up

-- A component reads the log lines a service keeps under a record linked to
-- it, and the service reads them on its reported lists, by when each line
-- arrived (coalesce(received_at, ts)), newest first (#3820). The index
-- 20261221170000 added is keyed on ts, so it could neither bound nor order
-- those reads: each one walked every line of the record, or every line the
-- service holds in the range. This one is keyed on the expression the reads
-- use, as log_line_component_arrival_idx is for a component's own lines.
-- Nothing reads a log line by instance and ts, so the ts-keyed one goes.
CREATE INDEX IF NOT EXISTS log_line_component_instance_arrival_idx
    ON public.log_line (component_id, instance, (coalesce(received_at, ts)) DESC)
    WHERE component_id IS NOT NULL;
DROP INDEX IF EXISTS public.log_line_component_instance_ts_idx;

-- migrate:down

CREATE INDEX IF NOT EXISTS log_line_component_instance_ts_idx
    ON public.log_line (component_id, instance, ts DESC) WHERE component_id IS NOT NULL;
DROP INDEX IF EXISTS public.log_line_component_instance_arrival_idx;
