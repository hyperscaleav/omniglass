-- migrate:up

-- The event lane's checks and indexes (#3820), as property's in the migration
-- before.
ALTER TABLE public.event VALIDATE CONSTRAINT event_owner_kind_check;
ALTER TABLE public.event VALIDATE CONSTRAINT event_owner_arc_check;
CREATE INDEX IF NOT EXISTS event_record_ts_idx ON public.event (record_id, ts DESC) WHERE record_id IS NOT NULL;

-- What a service reported, newest first, with what is about something (1) apart
-- from what is about a record linked to nothing (0): its reported page reads the
-- one alone, and stops at its limit however many records the service reports. The
-- statistics tell Postgres how many rows each has, which it does not learn from a
-- partial index.
DROP INDEX IF EXISTS public.event_upstream_ts_idx;
CREATE INDEX IF NOT EXISTS event_upstream_ts_idx ON public.event (upstream_component_id, num_nonnulls(component_id, system_id), ts DESC)
    WHERE upstream_component_id IS NOT NULL;
CREATE STATISTICS IF NOT EXISTS public.event_subject_count ON (num_nonnulls(component_id, system_id)) FROM public.event;

-- A component's own events: its page read every event of its time before.
CREATE INDEX IF NOT EXISTS event_component_ts_idx ON public.event (component_id, ts DESC) WHERE component_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.event_component_ts_idx;
DROP STATISTICS IF EXISTS public.event_subject_count;
DROP INDEX IF EXISTS public.event_upstream_ts_idx;
CREATE INDEX IF NOT EXISTS event_upstream_ts_idx ON public.event (upstream_component_id, ts DESC) WHERE upstream_component_id IS NOT NULL;
DROP INDEX IF EXISTS public.event_record_ts_idx;
