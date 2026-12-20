-- migrate:up

-- #3739: a log line can come through another component, as a metric, a property
-- and an event can. upstream_component_id is the component that reported it
-- (one that manages or schedules this one); component_id stays the component
-- the line is about. Null for a line the component reported itself, which is
-- nearly every line, so the add rewrites nothing. No foreign key: a deleted
-- upstream component's lines keep its id as history, as the value tables do.
ALTER TABLE public.log_line ADD COLUMN IF NOT EXISTS upstream_component_id uuid;

-- The upstream component's page lists the lines it reported for others, newest
-- first. Partial on the lines that name one, so a line a component reported
-- itself pays nothing for it.
-- Deliberately NOT concurrently, for the reasons
-- 20260813100000_property_system_owner_index.sql gives (dbmate's transaction,
-- and no INVALID index left behind on a failed build). The cost: each build
-- reads the whole table under a SHARE lock, so inserts into it wait until the
-- build ends, which grows with the table's history even though the partial
-- index holds only the rows that name an upstream component. A new migration
-- moves to a concurrent build once that wait is seconds, not milliseconds.
CREATE INDEX IF NOT EXISTS log_line_upstream_arrival_idx
    ON public.log_line (upstream_component_id, (coalesce(received_at, ts)) DESC)
    WHERE upstream_component_id IS NOT NULL;

-- The same for an event: the upstream component's page reads the events it
-- reported, newest first. The event table has no owner index (its reads walk a
-- time window), so without this each page load would scan the window of every
-- event. Partial on the events that name an upstream component, so an event a
-- component reported itself pays nothing for it.
CREATE INDEX IF NOT EXISTS event_upstream_ts_idx
    ON public.event (upstream_component_id, ts DESC)
    WHERE upstream_component_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.event_upstream_ts_idx;
DROP INDEX IF EXISTS public.log_line_upstream_arrival_idx;
ALTER TABLE public.log_line DROP COLUMN IF EXISTS upstream_component_id;
