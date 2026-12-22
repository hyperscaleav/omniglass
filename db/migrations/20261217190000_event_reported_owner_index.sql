-- migrate:up

-- #3739: the side panel reads what a managing component reported on one
-- component or one system. event_upstream_ts_idx finds that component's events
-- in a time range, but to return one thing's it walked every event the
-- component sent in the range and kept the ones on that thing. These two put
-- the owner first, so the read is a probe on (owner, upstream component) and
-- its cost is that thing's events, not the upstream component's.
--
-- Partial on the events that name an upstream component, as
-- event_upstream_ts_idx is, so an event a component reported itself pays
-- nothing for them. An event has one owner, so each row is in at most one of
-- the two.
-- Deliberately NOT concurrently, for the reasons
-- 20260813100000_property_system_owner_index.sql gives (dbmate's transaction,
-- and no INVALID index left behind on a failed build). The cost: each build
-- reads the whole table under a SHARE lock, so inserts into it wait until the
-- build ends, which grows with the table's history even though the partial
-- index holds only the rows that name an upstream component. A new migration
-- moves to a concurrent build once that wait is seconds, not milliseconds.
CREATE INDEX IF NOT EXISTS event_component_upstream_ts_idx
    ON public.event (component_id, upstream_component_id, ts DESC)
    WHERE upstream_component_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS event_system_upstream_ts_idx
    ON public.event (system_id, upstream_component_id, ts DESC)
    WHERE upstream_component_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.event_system_upstream_ts_idx;
DROP INDEX IF EXISTS public.event_component_upstream_ts_idx;
