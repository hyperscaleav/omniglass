-- migrate:up

-- A component reads the log lines a service keeps under a record linked to
-- it, and the service reads them on its reported lists, by when each line
-- arrived (coalesce(received_at, ts)), newest first (#3820). The index is
-- keyed on the expression the reads use, as log_line_component_arrival_idx is
-- for a component's own lines, so it both bounds and orders those reads.
-- Deliberately NOT concurrently, for the reasons
-- 20260813100000_property_system_owner_index.sql gives (dbmate's transaction,
-- and no INVALID index left behind on a failed build). The cost: the build
-- reads the whole log_line table, the largest there is, under a SHARE lock,
-- so log ingest waits until it ends, which grows with the table's history
-- (the index is partial only on component_id, which nearly every line has).
-- A new migration moves to a concurrent build once that wait is seconds, not
-- milliseconds.
CREATE INDEX IF NOT EXISTS log_line_component_instance_arrival_idx
    ON public.log_line (component_id, instance, (coalesce(received_at, ts)) DESC)
    WHERE component_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.log_line_component_instance_arrival_idx;
