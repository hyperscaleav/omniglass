-- migrate:up

-- A value a service reports about a record names both ends (#3820): its source,
-- the service (upstream_component_id) and the record it named (record_id), and
-- its subject, the component or system the record is linked to. With no link
-- the subject is empty and the row's owner is the record itself (owner_kind
-- 'record').
--
-- No stored value moves. Properties, events and log lines stored before this
-- name no record, and stay with the component they are on. The next migration is
-- the metric lane's.

ALTER TABLE public.service_record ADD COLUMN IF NOT EXISTS id uuid NOT NULL DEFAULT uuidv7();
CREATE UNIQUE INDEX IF NOT EXISTS service_record_id_key ON public.service_record (id);

-- Since when what the record sent has waited for its right link: the start of
-- a wrong one that was purged. The next link starts there, not at its own
-- proposal.
ALTER TABLE public.service_record ADD COLUMN IF NOT EXISTS unlinked_from timestamp with time zone;

-- Whether a link ever named the record. What such a record sent is kept as any
-- value is; one never linked goes whole once it is silent (PruneRecords). It is
-- on the record since a link goes with the component it named.
ALTER TABLE public.service_record ADD COLUMN IF NOT EXISTS was_linked boolean NOT NULL DEFAULT false;

-- A relationship may name a record its service never reported.
INSERT INTO public.service_record (service_id, key_id, value, was_linked)
SELECT upstream_component_id, key_id, value, true FROM public.manages_relationship
UNION
SELECT upstream_component_id, key_id, value, true FROM public.schedules_relationship
ON CONFLICT (service_id, key_id, value) DO UPDATE SET was_linked = true;

-- Properties, events and log lines.
ALTER TABLE public.property ADD COLUMN IF NOT EXISTS record_id uuid REFERENCES public.service_record(id) ON DELETE CASCADE;
ALTER TABLE public.event ADD COLUMN IF NOT EXISTS record_id uuid REFERENCES public.service_record(id) ON DELETE CASCADE;
ALTER TABLE public.log_line ADD COLUMN IF NOT EXISTS record_id uuid REFERENCES public.service_record(id) ON DELETE CASCADE;
DO $$
DECLARE
  t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['property', 'event'] LOOP
    EXECUTE format('ALTER TABLE public.%I DROP CONSTRAINT IF EXISTS %I', t, t || '_owner_kind_check');
    EXECUTE format('ALTER TABLE public.%I ADD CONSTRAINT %I CHECK (owner_kind IN (''component'', ''system'', ''location'', ''outpost'', ''record''))', t, t || '_owner_kind_check');
    EXECUTE format('ALTER TABLE public.%I DROP CONSTRAINT IF EXISTS %I', t, t || '_owner_arc_check');
    EXECUTE format('ALTER TABLE public.%I ADD CONSTRAINT %I CHECK (
      num_nonnulls(component_id, system_id, location_id, outpost_id) = CASE owner_kind WHEN ''record'' THEN 0 ELSE 1 END
      AND CASE owner_kind WHEN ''component'' THEN component_id WHEN ''system'' THEN system_id WHEN ''location'' THEN location_id
        WHEN ''outpost'' THEN outpost_id ELSE record_id END IS NOT NULL)', t, t || '_owner_arc_check');
  END LOOP;
END $$;
ALTER TABLE public.log_line ALTER COLUMN component_id DROP NOT NULL;
ALTER TABLE public.log_line DROP CONSTRAINT IF EXISTS log_line_subject_check;
ALTER TABLE public.log_line ADD CONSTRAINT log_line_subject_check CHECK (component_id IS NOT NULL OR record_id IS NOT NULL);
CREATE INDEX IF NOT EXISTS property_record_series_idx ON public.property (record_id, property_type_id, instance, ts DESC, id DESC) WHERE record_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS event_record_ts_idx ON public.event (record_id, ts DESC) WHERE record_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS log_line_record_ts_idx ON public.log_line (record_id, ts DESC) WHERE record_id IS NOT NULL;

-- What a service reported, newest first, with what is about something (1) apart
-- from what is about a record linked to nothing (0): its reported pages read the
-- one, its own Logs page the other, and each stops at its limit however many
-- records the service reports. The statistics tell Postgres how many rows each
-- has, which it does not learn from a partial index. A component's own events
-- get an index too: its page read every event of its time before. Every index
-- here reads the whole of its table, and writes to that table wait while it is
-- built.
DROP INDEX IF EXISTS public.event_upstream_ts_idx;
CREATE INDEX IF NOT EXISTS event_upstream_ts_idx ON public.event (upstream_component_id, num_nonnulls(component_id, system_id), ts DESC)
    WHERE upstream_component_id IS NOT NULL;
DROP INDEX IF EXISTS public.log_line_upstream_arrival_idx;
CREATE INDEX IF NOT EXISTS log_line_upstream_arrival_idx ON public.log_line (upstream_component_id, num_nonnulls(component_id), (coalesce(received_at, ts)) DESC)
    WHERE upstream_component_id IS NOT NULL;
CREATE STATISTICS IF NOT EXISTS public.event_subject_count ON (num_nonnulls(component_id, system_id)) FROM public.event;
CREATE STATISTICS IF NOT EXISTS public.log_line_subject_count ON (num_nonnulls(component_id)) FROM public.log_line;
CREATE INDEX IF NOT EXISTS event_component_ts_idx ON public.event (component_id, ts DESC) WHERE component_id IS NOT NULL;

-- When a property was last observed.
ALTER TABLE public.property_observed ADD COLUMN IF NOT EXISTS record_id uuid REFERENCES public.service_record(id) ON DELETE CASCADE;
ALTER TABLE public.property_observed DROP CONSTRAINT IF EXISTS property_observed_owner_arc_check;
ALTER TABLE public.property_observed ADD CONSTRAINT property_observed_owner_arc_check CHECK (num_nonnulls(component_id, system_id, location_id, outpost_id, record_id) = 1);
ALTER TABLE public.property_observed ALTER COLUMN owner_id SET EXPRESSION AS (COALESCE(component_id, system_id, location_id, outpost_id, record_id));
CREATE INDEX IF NOT EXISTS property_observed_record_idx ON public.property_observed (record_id) WHERE record_id IS NOT NULL;

-- A record with no subject keeps no time in state.
CREATE OR REPLACE FUNCTION public.property_state_trend_mark_dirty() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
  through timestamp with time zone;
BEGIN
  IF NOT EXISTS (SELECT 1 FROM added WHERE provenance IN ('observed', 'calculated') AND owner_kind <> 'record') THEN
    RETURN NULL;
  END IF;
  through := public.property_state_trend_announced();
  IF through IS NULL THEN
    RETURN NULL;
  END IF;
  INSERT INTO public.property_state_trend_dirty (owner_kind, owner_id, property_type_id, instance, hour)
  SELECT DISTINCT a.owner_kind, coalesce(a.component_id, a.system_id, a.location_id, a.outpost_id), a.property_type_id, a.instance,
    date_bin('1 hour', a.ts, timestamptz '2000-01-01 00:00:00+00')
  FROM added a
  WHERE a.provenance IN ('observed', 'calculated') AND a.ts < through AND a.owner_kind <> 'record'
  ON CONFLICT DO NOTHING;
  RETURN NULL;
END
$$;

CREATE OR REPLACE FUNCTION public.property_state_trend_mark_end() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO public.property_state_trend_end (owner_kind, owner_id, property_type_id, instance, ended_at)
  SELECT DISTINCT g.owner_kind, coalesce(g.component_id, g.system_id, g.location_id, g.outpost_id), g.property_type_id, g.instance, now()
  FROM gone g
  WHERE g.provenance IN ('observed', 'calculated') AND g.owner_kind <> 'record'
    AND NOT (
      (g.component_id IS NOT NULL AND EXISTS (SELECT 1 FROM public.property x WHERE x.component_id = g.component_id
        AND x.property_type_id = g.property_type_id AND x.instance = g.instance AND x.provenance IN ('observed', 'calculated')))
      OR (g.system_id IS NOT NULL AND EXISTS (SELECT 1 FROM public.property x WHERE x.system_id = g.system_id
        AND x.property_type_id = g.property_type_id AND x.instance = g.instance AND x.provenance IN ('observed', 'calculated')))
      OR (g.location_id IS NOT NULL AND EXISTS (SELECT 1 FROM public.property x WHERE x.location_id = g.location_id
        AND x.property_type_id = g.property_type_id AND x.instance = g.instance AND x.provenance IN ('observed', 'calculated')))
      OR (g.outpost_id IS NOT NULL AND EXISTS (SELECT 1 FROM public.property x WHERE x.outpost_id = g.outpost_id
        AND x.property_type_id = g.property_type_id AND x.instance = g.instance AND x.provenance IN ('observed', 'calculated'))))
  ON CONFLICT DO NOTHING;
  RETURN NULL;
END
$$;

-- migrate:down

-- What a record with no subject sent has no owner before this.
DROP INDEX IF EXISTS public.event_component_ts_idx;
DROP STATISTICS IF EXISTS public.log_line_subject_count;
DROP STATISTICS IF EXISTS public.event_subject_count;
DROP INDEX IF EXISTS public.event_upstream_ts_idx;
CREATE INDEX IF NOT EXISTS event_upstream_ts_idx ON public.event (upstream_component_id, ts DESC) WHERE upstream_component_id IS NOT NULL;
DROP INDEX IF EXISTS public.log_line_upstream_arrival_idx;
CREATE INDEX IF NOT EXISTS log_line_upstream_arrival_idx ON public.log_line (upstream_component_id, (coalesce(received_at, ts)) DESC) WHERE upstream_component_id IS NOT NULL;
DELETE FROM public.property WHERE owner_kind = 'record';
DELETE FROM public.event WHERE owner_kind = 'record';
DELETE FROM public.log_line WHERE component_id IS NULL;
DELETE FROM public.property_observed WHERE record_id IS NOT NULL;
ALTER TABLE public.property_observed DROP CONSTRAINT IF EXISTS property_observed_owner_arc_check;
ALTER TABLE public.property_observed ALTER COLUMN owner_id SET EXPRESSION AS (COALESCE(component_id, system_id, location_id, outpost_id));
ALTER TABLE public.property_observed ADD CONSTRAINT property_observed_owner_arc_check CHECK (num_nonnulls(component_id, system_id, location_id, outpost_id) = 1);
ALTER TABLE public.property_observed DROP COLUMN IF EXISTS record_id;
ALTER TABLE public.log_line DROP CONSTRAINT IF EXISTS log_line_subject_check;
ALTER TABLE public.log_line DROP COLUMN IF EXISTS record_id;
ALTER TABLE public.log_line ALTER COLUMN component_id SET NOT NULL;
DO $$
DECLARE
  t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['property', 'event'] LOOP
    EXECUTE format('ALTER TABLE public.%I DROP CONSTRAINT IF EXISTS %I', t, t || '_owner_arc_check');
    EXECUTE format('ALTER TABLE public.%I DROP CONSTRAINT IF EXISTS %I', t, t || '_owner_kind_check');
    EXECUTE format('ALTER TABLE public.%I DROP COLUMN IF EXISTS record_id', t);
    EXECUTE format('ALTER TABLE public.%I ADD CONSTRAINT %I CHECK (owner_kind IN (''component'', ''system'', ''location'', ''outpost''))', t, t || '_owner_kind_check');
    EXECUTE format('ALTER TABLE public.%I ADD CONSTRAINT %I CHECK (num_nonnulls(component_id, system_id, location_id, outpost_id) = 1
      AND CASE owner_kind WHEN ''component'' THEN component_id WHEN ''system'' THEN system_id WHEN ''location'' THEN location_id ELSE outpost_id END IS NOT NULL)', t, t || '_owner_arc_check');
  END LOOP;
END $$;
DROP INDEX IF EXISTS public.service_record_id_key;
ALTER TABLE public.service_record DROP COLUMN IF EXISTS was_linked;
ALTER TABLE public.service_record DROP COLUMN IF EXISTS unlinked_from;
ALTER TABLE public.service_record DROP COLUMN IF EXISTS id;
