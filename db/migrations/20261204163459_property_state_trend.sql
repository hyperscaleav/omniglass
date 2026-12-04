-- migrate:up
-- #3169: the property time-in-state rollup, the trend tier's twin for
-- properties (ADR-1276), kept sparse. A property series (owner, type,
-- instance) has rows only for the hours something happened to it (a
-- transition, or its end), one per value it held in the hour, holding the
-- seconds it held that value, so a window over availability can reach back as
-- far as retention.trend_days rather than the transitions' property_days.
-- Written by the server's compaction once the hour is past the late-data
-- horizon, from the observed and calculated transitions (what calc reads as
-- truth); a value carried into an hour counts from the hour's start. An hour
-- with no row holds whole the value the series' previous row held as its hour
-- ended (held_at_end): a state holds until it changes. value is the value's
-- text (value #>> '{}'), as calc reads it, of any length; the key holds its
-- SHA-256 (value_hash, written by the fold), so a long value never meets the
-- btree's row-size limit. seconds is exact to the microsecond, the resolution
-- of a transition's ts.
CREATE TABLE IF NOT EXISTS public.property_state_trend (
    component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    location_id uuid REFERENCES public.location(id) ON DELETE CASCADE,
    outpost_id uuid REFERENCES public.outpost(user_id) ON DELETE CASCADE,
    owner_id uuid GENERATED ALWAYS AS (coalesce(component_id, system_id, location_id, outpost_id)) STORED NOT NULL,
    property_type_id uuid NOT NULL REFERENCES public.property_type(id) ON DELETE CASCADE,
    instance text NOT NULL,
    hour timestamp with time zone NOT NULL,
    value text NOT NULL,
    value_hash bytea NOT NULL,
    seconds numeric(10,6) NOT NULL,
    held_at_end boolean NOT NULL,
    CONSTRAINT property_state_trend_pkey PRIMARY KEY (owner_id, property_type_id, instance, hour, value_hash),
    CONSTRAINT property_state_trend_owner_arc_check CHECK (num_nonnulls(component_id, system_id, location_id, outpost_id) = 1),
    CONSTRAINT property_state_trend_seconds_check CHECK (seconds > 0 AND seconds <= 3600)
);
-- The trend window's chunked prune, and each hour's fold, find hours through it.
CREATE INDEX IF NOT EXISTS property_state_trend_hour_brin ON public.property_state_trend USING brin (hour);
-- An owner's or a type's delete cascades by each column.
CREATE INDEX IF NOT EXISTS property_state_trend_component_idx ON public.property_state_trend (component_id) WHERE component_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS property_state_trend_system_idx ON public.property_state_trend (system_id) WHERE system_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS property_state_trend_location_idx ON public.property_state_trend (location_id) WHERE location_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS property_state_trend_outpost_idx ON public.property_state_trend (outpost_id) WHERE outpost_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS property_state_trend_type_idx ON public.property_state_trend (property_type_id);

-- Each hour's fold finds the transitions that landed in it through their ts.
CREATE INDEX IF NOT EXISTS property_ts_brin ON public.property USING brin (ts);

-- A (series, hour) the compaction had announced when an observed or
-- calculated transition landed in it: set by the property insert's trigger,
-- read and cleared by a compaction, which folds again the hour and every
-- closed hour after it up to the series' next transition.
CREATE TABLE IF NOT EXISTS public.property_state_trend_dirty (
    owner_kind text NOT NULL,
    owner_id uuid NOT NULL,
    property_type_id uuid NOT NULL,
    instance text NOT NULL,
    hour timestamp with time zone NOT NULL,
    CONSTRAINT property_state_trend_dirty_pkey PRIMARY KEY (owner_id, property_type_id, instance, hour)
);

-- When a series lost its last observed or calculated transition (an ended
-- table instance pruned, or any other delete that empties it): from then it
-- holds nothing, so the hour it ended in is folded with no carry past it.
-- Written by the property delete's trigger, read by the compaction.
CREATE TABLE IF NOT EXISTS public.property_state_trend_end (
    owner_kind text NOT NULL,
    owner_id uuid NOT NULL,
    property_type_id uuid NOT NULL,
    instance text NOT NULL,
    ended_at timestamp with time zone NOT NULL,
    CONSTRAINT property_state_trend_end_pkey PRIMARY KEY (owner_id, property_type_id, instance, ended_at)
);
CREATE INDEX IF NOT EXISTS property_state_trend_end_ended_at_idx ON public.property_state_trend_end (ended_at);

-- How far the compaction has closed hours, as metric_trend_mark holds it
-- (announced_through, compacted_through), and kept_from, the first hour the
-- rollup answers for every series: where the first pass began, moved up by the
-- trend window's prune (which keeps, before it, each series' newest hour, the
-- carry into the first hour kept). One row, written by the compaction.
CREATE TABLE IF NOT EXISTS public.property_state_trend_mark (
    id boolean DEFAULT true NOT NULL,
    announced_through timestamp with time zone NOT NULL,
    compacted_through timestamp with time zone NOT NULL,
    kept_from timestamp with time zone NOT NULL,
    CONSTRAINT property_state_trend_mark_pkey PRIMARY KEY (id),
    CONSTRAINT property_state_trend_mark_one_row CHECK (id),
    CONSTRAINT property_state_trend_mark_order CHECK (kept_from <= compacted_through AND compacted_through <= announced_through)
);

-- What a property insert dirties against: the announced mark, read after
-- taking the rollup's lock shared, so a compaction that takes it exclusive
-- after announcing knows every insert still to read the mark reads the new
-- one (metric_trend_announced's protocol).
CREATE OR REPLACE FUNCTION public.property_state_trend_announced() RETURNS timestamp with time zone
LANGUAGE plpgsql VOLATILE AS $f$
DECLARE
  through timestamp with time zone;
BEGIN
  PERFORM pg_advisory_xact_lock_shared(hashtextextended('property_state_trend:announce', 0));
  SELECT announced_through INTO through FROM public.property_state_trend_mark;
  RETURN through;
END
$f$;

-- Every property insert, whatever path writes it, marks each announced hour
-- an observed or calculated transition lands in, once per statement.
CREATE OR REPLACE FUNCTION public.property_state_trend_mark_dirty() RETURNS trigger
LANGUAGE plpgsql AS $f$
DECLARE
  through timestamp with time zone;
BEGIN
  IF NOT EXISTS (SELECT 1 FROM added WHERE provenance IN ('observed', 'calculated')) THEN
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
  WHERE a.provenance IN ('observed', 'calculated') AND a.ts < through
  ON CONFLICT DO NOTHING;
  RETURN NULL;
END
$f$;

-- Every property delete that leaves a series no observed or calculated
-- transition records the series' end, once per statement.
CREATE OR REPLACE FUNCTION public.property_state_trend_mark_end() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.property_state_trend_end (owner_kind, owner_id, property_type_id, instance, ended_at)
  SELECT DISTINCT g.owner_kind, coalesce(g.component_id, g.system_id, g.location_id, g.outpost_id), g.property_type_id, g.instance, now()
  FROM gone g
  WHERE g.provenance IN ('observed', 'calculated')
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
$f$;

DROP TRIGGER IF EXISTS property_state_trend_end ON public.property;
CREATE TRIGGER property_state_trend_end AFTER DELETE ON public.property
  REFERENCING OLD TABLE AS gone FOR EACH STATEMENT EXECUTE FUNCTION public.property_state_trend_mark_end();

DROP TRIGGER IF EXISTS property_state_trend_dirty ON public.property;
CREATE TRIGGER property_state_trend_dirty AFTER INSERT ON public.property
  REFERENCING NEW TABLE AS added FOR EACH STATEMENT EXECUTE FUNCTION public.property_state_trend_mark_dirty();

-- migrate:down
DROP TRIGGER IF EXISTS property_state_trend_end ON public.property;
DROP FUNCTION IF EXISTS public.property_state_trend_mark_end();
DROP TRIGGER IF EXISTS property_state_trend_dirty ON public.property;
DROP FUNCTION IF EXISTS public.property_state_trend_mark_dirty();
DROP FUNCTION IF EXISTS public.property_state_trend_announced();
DROP TABLE IF EXISTS public.property_state_trend_mark;
DROP TABLE IF EXISTS public.property_state_trend_end;
DROP TABLE IF EXISTS public.property_state_trend_dirty;
DROP INDEX IF EXISTS public.property_ts_brin;
DROP TABLE IF EXISTS public.property_state_trend;
