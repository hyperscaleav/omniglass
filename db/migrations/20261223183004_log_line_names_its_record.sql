-- migrate:up

-- The log lane's check and indexes (#3820), as the event lane's in the migration
-- before: a service's reported lines read what is about something (1), its own
-- Logs page what is about a record linked to nothing (0).
ALTER TABLE public.log_line VALIDATE CONSTRAINT log_line_subject_check;
CREATE INDEX IF NOT EXISTS log_line_record_ts_idx ON public.log_line (record_id, ts DESC) WHERE record_id IS NOT NULL;
DROP INDEX IF EXISTS public.log_line_upstream_arrival_idx;
CREATE INDEX IF NOT EXISTS log_line_upstream_arrival_idx ON public.log_line (upstream_component_id, num_nonnulls(component_id), (coalesce(received_at, ts)) DESC)
    WHERE upstream_component_id IS NOT NULL;
CREATE STATISTICS IF NOT EXISTS public.log_line_subject_count ON (num_nonnulls(component_id)) FROM public.log_line;

-- Whether a component holds any line of a service's, which the service's delete
-- asks of each one it reported on (historyLost). Only a line a service reported
-- is in it, as in the event lane's own
-- (event_component_upstream_ts_idx).
CREATE INDEX IF NOT EXISTS log_line_component_upstream_arrival_idx ON public.log_line (component_id, upstream_component_id, (coalesce(received_at, ts)) DESC)
    WHERE upstream_component_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.log_line_component_upstream_arrival_idx;
DROP STATISTICS IF EXISTS public.log_line_subject_count;
DROP INDEX IF EXISTS public.log_line_upstream_arrival_idx;
CREATE INDEX IF NOT EXISTS log_line_upstream_arrival_idx ON public.log_line (upstream_component_id, (coalesce(received_at, ts)) DESC) WHERE upstream_component_id IS NOT NULL;
DROP INDEX IF EXISTS public.log_line_record_ts_idx;
