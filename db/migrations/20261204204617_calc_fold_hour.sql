-- migrate:up
-- #3103: incremental calc folds. A combinable metric fold over a long window
-- (a month, a year) keeps each closed hour's partial per (rule, input, owner),
-- so each computation reads its open tail, its partial edge hour, the kept
-- rows, and only the closed hours a late sample has dirtied since they were
-- kept. An ordinary logged table: the partials are derived, but durable and
-- replicated like every other tier.
--
-- A partial is window-independent: the fold of that hour alone (the count,
-- sum, least, greatest, first and last and when they fell, across the owner's
-- series of the key), so a window that moves or changes reuses every hour it
-- still covers. gen is the dirty generation the
-- computation read for the hour before it read the hour's data
-- (calc_fold_dirty): the partial is current while the hour's generation still
-- equals it.
CREATE TABLE IF NOT EXISTS public.calc_fold_hour (
    rule_id uuid NOT NULL,
    position integer NOT NULL,
    component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    owner_id uuid GENERATED ALWAYS AS (coalesce(component_id, system_id)) STORED NOT NULL,
    hour timestamp with time zone NOT NULL,
    gen bigint NOT NULL,
    -- How many rows the hour's partial folded (samples and trend rows), for
    -- the fold's cost figure.
    rows_read bigint NOT NULL,
    -- A combinable metric fold's parts (null when the hour held no sample).
    n bigint,
    sm double precision,
    mn double precision,
    mx double precision,
    fv double precision,
    first_at timestamp with time zone,
    lv double precision,
    last_at timestamp with time zone,
    -- The first instant of the hour the series covered (null for none).
    covered_from timestamp with time zone,
    CONSTRAINT calc_fold_hour_pkey PRIMARY KEY (rule_id, position, owner_id, hour),
    CONSTRAINT calc_fold_hour_input_fkey FOREIGN KEY (rule_id, position)
        REFERENCES public.calc_rule_input(rule_id, position) ON DELETE CASCADE,
    CONSTRAINT calc_fold_hour_owner_arc_check CHECK (num_nonnulls(component_id, system_id) = 1)
);
-- The retention prune finds old hours through it; an owner's delete cascades
-- by each arc column.
CREATE INDEX IF NOT EXISTS calc_fold_hour_hour_brin ON public.calc_fold_hour USING brin (hour);
CREATE INDEX IF NOT EXISTS calc_fold_hour_component_idx ON public.calc_fold_hour (component_id) WHERE component_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS calc_fold_hour_system_idx ON public.calc_fold_hour (system_id) WHERE system_id IS NOT NULL;

-- A closed hour of an owner's key that changed after a fold may have kept its
-- partial: a sample landed in it late, or (hour -infinity) a
-- series of the key was deleted whole. Each change takes the next value of
-- calc_fold_dirty_gen, so a partial kept before it no longer matches. Keyed
-- by owner and key type alone (no instance: a late sample on one instance
-- also redoes a fold of another, which is rare and sound, and keeps free text
-- out of the key). Written by the metric insert statement and the series
-- delete trigger, read by the folds, pruned by age (dirtied_at).
CREATE SEQUENCE IF NOT EXISTS public.calc_fold_dirty_gen;
CREATE TABLE IF NOT EXISTS public.calc_fold_dirty (
    owner_id uuid NOT NULL,
    type_id uuid NOT NULL,
    hour timestamp with time zone NOT NULL,
    gen bigint NOT NULL,
    dirtied_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT calc_fold_dirty_pkey PRIMARY KEY (owner_id, type_id, hour)
);
CREATE INDEX IF NOT EXISTS calc_fold_dirty_dirtied_at_idx ON public.calc_fold_dirty (dirtied_at);

-- The folds' marks, on the trend's mark row: a sample dated before
-- fold_announced_through dirties its hour for the folds, and a fold keeps
-- only hours before fold_closed_through, which moves to an announced mark
-- once every insert that read the mark before it has drained (the trend
-- lock's protocol). -infinity until the calc tick first moves them.
-- Guarded on the narrow metric lane's tables, so the legacy backfill tests can
-- stand this file beside the wide lane (the forward migrate adds them).
DO $$
BEGIN
  IF to_regclass('public.metric_trend_mark') IS NOT NULL THEN
    ALTER TABLE public.metric_trend_mark ADD COLUMN IF NOT EXISTS fold_announced_through timestamp with time zone DEFAULT '-infinity' NOT NULL;
    ALTER TABLE public.metric_trend_mark ADD COLUMN IF NOT EXISTS fold_closed_through timestamp with time zone DEFAULT '-infinity' NOT NULL;
  END IF;
END
$$;

-- What a metric insert dirties against, for the trend and the folds at once:
-- the later of the two announced marks, read after taking the trend lock
-- shared (metric_trend_announced's protocol). An on-time sample is before
-- neither, so the insert reads this one row, as it read the trend's alone.
CREATE OR REPLACE FUNCTION public.metric_fold_announced() RETURNS timestamp with time zone
LANGUAGE plpgsql VOLATILE AS $f$
DECLARE
  through timestamp with time zone;
BEGIN
  PERFORM pg_advisory_xact_lock_shared(hashtextextended('metric_trend:announce', 0));
  SELECT greatest(announced_through, fold_announced_through) INTO through FROM public.metric_trend_mark;
  RETURN through;
END
$f$;

-- A metric series deleted whole (an ended table instance's prune) dirties its
-- owner's key for the folds at every hour.
CREATE OR REPLACE FUNCTION public.calc_fold_series_gone() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.calc_fold_dirty (owner_id, type_id, hour, gen)
  SELECT d.owner_id, d.metric_type_id, '-infinity', nextval('public.calc_fold_dirty_gen')
  FROM (SELECT DISTINCT g.owner_id, g.metric_type_id FROM gone g
    WHERE g.provenance IN ('observed', 'calculated') ORDER BY 1, 2) d
  ON CONFLICT (owner_id, type_id, hour) DO UPDATE SET gen = excluded.gen, dirtied_at = excluded.dirtied_at;
  RETURN NULL;
END
$f$;
DO $$
BEGIN
  IF to_regclass('public.metric_series') IS NOT NULL THEN
    DROP TRIGGER IF EXISTS calc_fold_series_gone ON public.metric_series;
    CREATE TRIGGER calc_fold_series_gone AFTER DELETE ON public.metric_series
      REFERENCING OLD TABLE AS gone FOR EACH STATEMENT EXECUTE FUNCTION public.calc_fold_series_gone();
  END IF;
END
$$;

-- migrate:down
DROP TRIGGER IF EXISTS calc_fold_series_gone ON public.metric_series;
DROP FUNCTION IF EXISTS public.calc_fold_series_gone();
DROP FUNCTION IF EXISTS public.metric_fold_announced();
ALTER TABLE public.metric_trend_mark DROP COLUMN IF EXISTS fold_closed_through;
ALTER TABLE public.metric_trend_mark DROP COLUMN IF EXISTS fold_announced_through;
DROP TABLE IF EXISTS public.calc_fold_dirty;
DROP SEQUENCE IF EXISTS public.calc_fold_dirty_gen;
DROP TABLE IF EXISTS public.calc_fold_hour;
