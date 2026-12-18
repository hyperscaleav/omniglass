-- migrate:up

-- #3739: the side panel reads what a service reported on one component or one
-- system. event_observed_by_ts_idx finds the service's events in a time range,
-- but to return one thing's it walked every event the service sent in the
-- range and kept the ones on that thing. These two put the owner first, so the
-- read is a probe on (owner, service) and its cost is that thing's events, not
-- the service's.
--
-- Partial on the events that name a service, as event_observed_by_ts_idx is, so
-- an event a component reported itself pays nothing for them. An event has one
-- owner, so each row is in at most one of the two.
CREATE INDEX IF NOT EXISTS event_component_observed_by_ts_idx
    ON public.event (component_id, observed_by_id, ts DESC)
    WHERE observed_by_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS event_system_observed_by_ts_idx
    ON public.event (system_id, observed_by_id, ts DESC)
    WHERE observed_by_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.event_system_observed_by_ts_idx;
DROP INDEX IF EXISTS public.event_component_observed_by_ts_idx;
