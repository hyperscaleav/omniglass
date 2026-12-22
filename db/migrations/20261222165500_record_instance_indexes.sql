-- migrate:up

-- A service keeps the events it reports about a record on itself, under the
-- record's instance (#3820), and a component reads them through the
-- relationship that links the record to it. Reading one record's events then
-- needs the service's rows of one instance, newest first, without reading
-- every row the service holds. A component's own events read by the same
-- index. The log lines' index is keyed on arrival and comes in
-- 20261222165503.
-- Deliberately NOT concurrently, for the reasons
-- 20260813100000_property_system_owner_index.sql gives (dbmate's transaction,
-- and no INVALID index left behind on a failed build). The cost: the build
-- reads the whole event table under a SHARE lock, so event inserts wait until
-- it ends, which grows with the table's history (the index is partial only on
-- component_id, which nearly every event has). A new migration moves to a
-- concurrent build once that wait is seconds, not milliseconds.
CREATE INDEX IF NOT EXISTS event_component_instance_ts_idx ON public.event (component_id, instance, ts DESC) WHERE component_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.event_component_instance_ts_idx;
