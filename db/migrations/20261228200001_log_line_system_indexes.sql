-- migrate:up

-- The check and the indexes of a system's log lines (#3772). Each reads the
-- whole table once. Writes to log_line wait until this commits, and from the
-- drop of the reported-lines index, reads of it wait too.
ALTER TABLE public.log_line VALIDATE CONSTRAINT log_line_subject_check;

-- One system's lines, newest first. Partial, as the next, so a line about a
-- component pays nothing for it.
CREATE INDEX IF NOT EXISTS log_line_system_arrival_idx ON public.log_line (system_id, (coalesce(received_at, ts)) DESC)
    WHERE system_id IS NOT NULL;

-- Whether a system holds any line of a service's, which the service's delete
-- asks, as log_line_component_upstream_arrival_idx answers for a component.
CREATE INDEX IF NOT EXISTS log_line_system_upstream_arrival_idx ON public.log_line (system_id, upstream_component_id, (coalesce(received_at, ts)) DESC)
    WHERE system_id IS NOT NULL AND upstream_component_id IS NOT NULL;

-- A service's lines about something (1) apart from those about a record linked
-- to nothing (0), where something is now a component or a system, as the event
-- lane has it.
DROP INDEX IF EXISTS public.log_line_upstream_arrival_idx;
CREATE INDEX IF NOT EXISTS log_line_upstream_arrival_idx ON public.log_line (upstream_component_id, num_nonnulls(component_id, system_id), (coalesce(received_at, ts)) DESC)
    WHERE upstream_component_id IS NOT NULL;
DROP STATISTICS IF EXISTS public.log_line_subject_count;
CREATE STATISTICS IF NOT EXISTS public.log_line_subject_count ON (num_nonnulls(component_id, system_id)) FROM public.log_line;

-- migrate:down

DROP STATISTICS IF EXISTS public.log_line_subject_count;
DROP INDEX IF EXISTS public.log_line_upstream_arrival_idx;
CREATE INDEX IF NOT EXISTS log_line_upstream_arrival_idx ON public.log_line (upstream_component_id, num_nonnulls(component_id), (coalesce(received_at, ts)) DESC)
    WHERE upstream_component_id IS NOT NULL;
CREATE STATISTICS IF NOT EXISTS public.log_line_subject_count ON (num_nonnulls(component_id)) FROM public.log_line;
DROP INDEX IF EXISTS public.log_line_system_upstream_arrival_idx;
DROP INDEX IF EXISTS public.log_line_system_arrival_idx;
