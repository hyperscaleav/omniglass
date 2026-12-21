-- migrate:up

-- A service keeps the events it reports about a record on itself, under the
-- record's instance (#3820), and a component reads them through the
-- relationship that links the record to it. Reading one record's events then
-- needs the service's events of one instance, newest first, without reading
-- every event the service holds. A component's own events read by the same
-- index.
CREATE INDEX IF NOT EXISTS event_component_instance_ts_idx ON public.event (component_id, instance, ts DESC) WHERE component_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.event_component_instance_ts_idx;
