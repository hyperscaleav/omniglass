-- migrate:up

-- The check and the indexes of a system's log lines (#3772). Each reads the
-- whole table once: reads go on meanwhile, and writes wait. Built plainly and
-- not CONCURRENTLY, as every index here is
-- (20260813100000_property_system_owner_index.sql). A concurrent build also
-- hangs a second migrate run: that run waits for the migration lock inside a
-- statement, and the build waits for that statement to end.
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
CREATE INDEX IF NOT EXISTS log_line_upstream_subject_arrival_idx ON public.log_line (upstream_component_id, num_nonnulls(component_id, system_id), (coalesce(received_at, ts)) DESC)
    WHERE upstream_component_id IS NOT NULL;
DROP STATISTICS IF EXISTS public.log_line_subject_count;
CREATE STATISTICS IF NOT EXISTS public.log_line_subject_count ON (num_nonnulls(component_id, system_id)) FROM public.log_line;

-- Last, so no read waits on a build: the drop locks reads out only until the
-- commit that follows it.
DROP INDEX IF EXISTS public.log_line_upstream_arrival_idx;

-- migrate:down

DROP STATISTICS IF EXISTS public.log_line_subject_count;
CREATE STATISTICS IF NOT EXISTS public.log_line_subject_count ON (num_nonnulls(component_id)) FROM public.log_line;
CREATE INDEX IF NOT EXISTS log_line_upstream_arrival_idx ON public.log_line (upstream_component_id, num_nonnulls(component_id), (coalesce(received_at, ts)) DESC)
    WHERE upstream_component_id IS NOT NULL;
DROP INDEX IF EXISTS public.log_line_upstream_subject_arrival_idx;
DROP INDEX IF EXISTS public.log_line_system_upstream_arrival_idx;
DROP INDEX IF EXISTS public.log_line_system_arrival_idx;
