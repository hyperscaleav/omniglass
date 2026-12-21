-- migrate:up

-- A service keeps the events and log lines it reports about a record on
-- itself, under the record's instance (#3820), and a component reads them
-- through the relationship that links the record to it. Reading one record's
-- events or lines then needs the service's rows of one instance, newest
-- first, without reading every row the service holds. A component's own rows
-- read by the same indexes.
CREATE INDEX IF NOT EXISTS event_component_instance_ts_idx ON public.event (component_id, instance, ts DESC) WHERE component_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS log_line_component_instance_ts_idx ON public.log_line (component_id, instance, ts DESC) WHERE component_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.log_line_component_instance_ts_idx;
DROP INDEX IF EXISTS public.event_component_instance_ts_idx;
