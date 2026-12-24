-- migrate:up

-- The metric lane's part of a value naming its record (#3820). A series is given
-- its record where the service was only ever linked to its owner by one. No
-- sample moves.

-- How many times what the match proposes for the record changed while nothing
-- was linked. A metric series of a record with no subject starts afresh at
-- each one, so an approval, which starts at a proposal, gives whole series
-- their subject and moves next to no samples.
ALTER TABLE public.service_record ADD COLUMN IF NOT EXISTS proposal integer NOT NULL DEFAULT 0;

-- Metric series.
ALTER TABLE public.metric_series ADD COLUMN IF NOT EXISTS record_id uuid REFERENCES public.service_record(id) ON DELETE CASCADE;
ALTER TABLE public.metric_series ADD COLUMN IF NOT EXISTS record_proposal integer NOT NULL DEFAULT 0;

-- The values stored so far already name both ends, but not which record. A
-- series is that of the one record the service was ever linked to its owner
-- by. Where there were more the rows do not say, and it stays unnamed: what
-- the service reports next starts a series beside it. This comes before the old
-- key goes, since that is what finds a series by its owner: after, each link read
-- every series there is.
WITH link AS (
  SELECT upstream_component_id AS up, coalesce(downstream_component_id, downstream_system_id) AS down, key_id, value FROM public.manages_relationship
  UNION
  SELECT upstream_component_id, downstream_system_id, key_id, value FROM public.schedules_relationship
), one AS (
  SELECT up, down, (array_agg(key_id))[1] AS key_id, min(value) AS value FROM link GROUP BY up, down HAVING count(*) = 1
)
UPDATE public.metric_series s SET record_id = r.id
FROM one o JOIN public.service_record r ON r.service_id = o.up AND r.key_id = o.key_id AND r.value = o.value
WHERE s.upstream_component_id = o.up AND s.owner_id = o.down AND s.record_id IS NULL;

ALTER TABLE public.metric_series DROP CONSTRAINT IF EXISTS metric_series_owner_kind_check;
ALTER TABLE public.metric_series ADD CONSTRAINT metric_series_owner_kind_check CHECK (owner_kind IN ('component', 'system', 'location', 'outpost', 'record'));
ALTER TABLE public.metric_series DROP CONSTRAINT IF EXISTS metric_series_owner_arc_check;
ALTER TABLE public.metric_series ADD CONSTRAINT metric_series_owner_arc_check CHECK (
  num_nonnulls(component_id, system_id, location_id, outpost_id) = CASE owner_kind WHEN 'record' THEN 0 ELSE 1 END
  AND CASE owner_kind WHEN 'component' THEN component_id WHEN 'system' THEN system_id WHEN 'location' THEN location_id
    WHEN 'outpost' THEN outpost_id ELSE record_id END IS NOT NULL
  AND (record_id IS NULL OR upstream_component_id IS NOT NULL)
  AND (record_proposal = 0 OR owner_kind = 'record'));
DROP INDEX IF EXISTS public.metric_series_key;
ALTER TABLE public.metric_series ALTER COLUMN owner_id SET EXPRESSION AS (COALESCE(component_id, system_id, location_id, outpost_id, record_id));

CREATE UNIQUE INDEX IF NOT EXISTS metric_series_key ON public.metric_series (owner_id, metric_type_id, instance, provenance, source,
  collector_outpost_id, upstream_component_id, record_id, record_proposal) NULLS NOT DISTINCT;
CREATE INDEX IF NOT EXISTS metric_series_record_idx ON public.metric_series (record_id) WHERE record_id IS NOT NULL;

-- A record named above keeps values.
UPDATE public.service_record r SET has_values = true
WHERE NOT r.has_values AND EXISTS (SELECT 1 FROM public.metric_series s WHERE s.record_id = r.id);

-- What a link made, ended or purged still has to do. A row of a value lane is
-- stored values still to be given their subject, a slice at a time: one for each
-- lane of a link, and on the metric lane one for each series whose samples fall
-- on both sides of the link's start. was_id narrows a purged link's to the
-- values about what that link named. The at_ columns are the last row a slice
-- gave its subject: the next goes on from there.
--
-- A 'rules' row is a component or system whose values changed hands. While it
-- stands, no rule that looks back over time evaluates that component. Once the
-- record's other rows are done, every rule there looks again, and it goes. A
-- deleted service's names no record.
CREATE TABLE IF NOT EXISTS public.record_value_move (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    lane text NOT NULL CHECK (lane IN ('metric', 'property', 'event', 'log_line', 'rules')),
    record_id uuid REFERENCES public.service_record(id) ON DELETE CASCADE,
    component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    was_id uuid,
    at_type uuid,
    at_instance text,
    at_ts timestamp with time zone,
    at_id bigint,
    from_series bigint REFERENCES public.metric_series(id) ON DELETE CASCADE,
    to_series bigint REFERENCES public.metric_series(id) ON DELETE CASCADE,
    from_at timestamp with time zone,
    until_at timestamp with time zone,
    CHECK ((lane = 'metric') = (from_series IS NOT NULL AND to_series IS NOT NULL)),
    CHECK ((lane = 'rules') = (from_at IS NULL AND until_at IS NULL)),
    CHECK (lane = 'rules' OR record_id IS NOT NULL),
    CHECK (num_nonnulls(component_id, system_id) <= 1),
    CHECK (lane <> 'rules' OR num_nonnulls(component_id, system_id) = 1)
);
CREATE INDEX IF NOT EXISTS record_value_move_rules_idx ON public.record_value_move ((coalesce(component_id, system_id))) WHERE lane = 'rules';
-- A turn takes the next few of its lane, and must not read past the others.
CREATE INDEX IF NOT EXISTS record_value_move_lane_idx ON public.record_value_move (lane, id);
CREATE INDEX IF NOT EXISTS record_value_move_record_idx ON public.record_value_move (record_id, lane);

-- migrate:down

DROP TABLE IF EXISTS public.record_value_move;
-- What a record with no subject sent has no owner before this.
DELETE FROM public.metric_series WHERE owner_kind = 'record';
-- Two records of one service on one thing were one series. The older one takes
-- the samples of the others, and is folded again.
CREATE TEMPORARY TABLE one_series ON COMMIT DROP AS
  SELECT s.id, min(s.id) OVER (PARTITION BY s.owner_id, s.metric_type_id, s.instance, s.provenance, s.source, s.collector_outpost_id, s.upstream_component_id) AS keep
  FROM public.metric_series s;
DELETE FROM public.metric_block b USING one_series o WHERE o.id <> o.keep AND b.series_id IN (o.id, o.keep);
INSERT INTO public.metric_trend_dirty (series_id, hour)
  SELECT DISTINCT o.keep, h.hour FROM one_series o JOIN public.metric_trend h ON h.series_id IN (o.id, o.keep) WHERE o.id <> o.keep
  ON CONFLICT DO NOTHING;
UPDATE public.metric m SET series_id = o.keep FROM one_series o WHERE o.id <> o.keep AND m.series_id = o.id;
DELETE FROM public.metric_series s USING one_series o WHERE o.id <> o.keep AND s.id = o.id;
ALTER TABLE public.metric_series DROP CONSTRAINT IF EXISTS metric_series_owner_arc_check;
ALTER TABLE public.metric_series DROP CONSTRAINT IF EXISTS metric_series_owner_kind_check;
DROP INDEX IF EXISTS public.metric_series_key;
ALTER TABLE public.metric_series ALTER COLUMN owner_id SET EXPRESSION AS (COALESCE(component_id, system_id, location_id, outpost_id));
ALTER TABLE public.metric_series DROP COLUMN IF EXISTS record_proposal;
ALTER TABLE public.metric_series DROP COLUMN IF EXISTS record_id;
ALTER TABLE public.metric_series ADD CONSTRAINT metric_series_owner_kind_check CHECK (owner_kind IN ('component', 'system', 'location', 'outpost'));
ALTER TABLE public.metric_series ADD CONSTRAINT metric_series_owner_arc_check CHECK (num_nonnulls(component_id, system_id, location_id, outpost_id) = 1
  AND CASE owner_kind WHEN 'component' THEN component_id WHEN 'system' THEN system_id WHEN 'location' THEN location_id ELSE outpost_id END IS NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS metric_series_key ON public.metric_series (owner_id, metric_type_id, instance, provenance, source, collector_outpost_id, upstream_component_id) NULLS NOT DISTINCT;
ALTER TABLE public.service_record DROP COLUMN IF EXISTS proposal;
