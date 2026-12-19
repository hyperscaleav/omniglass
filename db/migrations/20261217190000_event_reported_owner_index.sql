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
CREATE INDEX IF NOT EXISTS event_component_upstream_ts_idx
    ON public.event (component_id, upstream_component_id, ts DESC)
    WHERE upstream_component_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS event_system_upstream_ts_idx
    ON public.event (system_id, upstream_component_id, ts DESC)
    WHERE upstream_component_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.event_system_upstream_ts_idx;
DROP INDEX IF EXISTS public.event_component_upstream_ts_idx;
