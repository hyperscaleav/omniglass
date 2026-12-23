-- migrate:up

-- A service keeps the values it reports about a record on itself, under the
-- record (#3820, ADR-3820). Before #3820 the server stored a matched record's
-- values on the component the record was matched to, naming the service in
-- upstream_component_id and in source as <service>/<endpoint>. This moves
-- those values back onto the service: the same rows, the same ids, the same
-- values and the same times, each now on the service, under the record's
-- instance (the record's key id, a colon and its value, so two keys that
-- share a value keep apart), its source the endpoint alone, with no
-- upstream_component_id. The
-- component reads them through the relationship as it reads every value the
-- service reports now, so its page shows the same values before and after.
--
-- Only a component's values whose record is plain to see move: the service
-- has exactly one relationship, ever, to the component, and it is live. Then
-- every value the service stored on the component is that record's. Where the
-- service has had more than one (a record that moved away and back, or two
-- records about one component), the stored rows do not say which record each
-- came from, so they stay where they are, and the component still reads them
-- as its own. These stay too:
--   * a value about a part of the component (a row with an instance of its
--     own), since a part is not read through the relationship yet;
--   * a value on a system, since a record placed on a system still lands on
--     the system;
--   * a rule's own output (a calculated value, or a derived or caused event),
--     which is the component's own;
--   * a metric series whose new key the service already holds, so no two
--     series are merged and no sample is retimed;
--   * a value dated more than five minutes ahead of now, because a device's
--     clock ran ahead. The record's values follow it to the next component it
--     is matched to, so a value dated ahead would outrank that component's
--     real reports until its date came, and then show in its history for good.
--     The server stores a new row dated so far ahead at its arrival
--     (ADR-3820, point 10), but a stored row keeps its time, since history is
--     kept as it was written, so it stays with the component it was about. A
--     metric series or a property's rows stay whole when their newest is dated
--     ahead, so no series is split; an event or a line stays alone.
--
-- A history read takes a record's values from when its relationship began. A
-- value the device dated before that (a late push, a clock ahead) would drop
-- out of the component's history, so a relationship that began after its
-- record's first moved value is dated back to it. The relationship's history
-- records that as one change.
--
-- State worked out from the rows is brought along, since nothing else would
-- write it again: when each property was last seen, the property time-in-state
-- rollup, and the hours a calc rule keeps for a metric it folds.
--
-- Run again, it changes nothing: a moved row names no upstream_component_id,
-- so no row is picked twice, and no relationship is dated back twice.
--
-- One transaction, on purpose: a component must never read half its values
-- moved and half not, and dbmate runs a migration as one transaction. The
-- cost: it rewrites every moved metric series, property, event and log line
-- row in that one transaction, holding each row's lock and leaving a dead
-- tuple behind it until it commits, and the first-value scans read each
-- moved component's rows of the service. So it grows with the history the
-- fleet holds of matched records. At this release no install holds more than
-- a lab's worth (no production install yet), so it is seconds. A fleet with
-- months of such history would want it moved in bounded batches instead.

-- The metric series that stay on a component. A landing asks, for each
-- component a record it carries leads to, whether it still holds one. Nothing
-- writes such a series any more, so the index stays nearly empty and costs a
-- landing one probe.
CREATE INDEX IF NOT EXISTS metric_series_component_upstream_idx ON public.metric_series (owner_id)
    WHERE owner_kind = 'component' AND upstream_component_id IS NOT NULL;

CREATE TEMP TABLE record_move ON COMMIT DROP AS
SELECT r.id, r.upstream_component_id AS service, r.downstream_component_id AS component, r.key_id::text || ':' || r.value AS record
FROM public.manages_relationship r
WHERE r.ended_at IS NULL
  AND r.downstream_component_id IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM public.manages_relationship o
      WHERE o.upstream_component_id = r.upstream_component_id
        AND o.downstream_component_id = r.downstream_component_id
        AND o.id <> r.id);

-- The metric series that move. Of two that would share a key, the older one,
-- by id, moves.
CREATE TEMP TABLE record_move_series ON COMMIT DROP AS
SELECT DISTINCT ON (m.service, s.metric_type_id, m.record, n.source, s.collector_outpost_id)
    s.id, m.id AS link, m.service, m.component, m.record, s.metric_type_id, n.source
FROM record_move m
JOIN public.metric_series s
  ON s.component_id = m.component AND s.upstream_component_id = m.service AND s.instance = '' AND s.provenance = 'observed'
CROSS JOIN LATERAL (SELECT substr(s.source, strpos(s.source, '/') + 1) AS source) n
WHERE NOT EXISTS (
      SELECT 1 FROM public.metric_series t
      WHERE t.owner_id = m.service AND t.metric_type_id = s.metric_type_id AND t.instance = m.record
        AND t.provenance = s.provenance AND t.source = n.source
        AND t.collector_outpost_id IS NOT DISTINCT FROM s.collector_outpost_id AND t.upstream_component_id IS NULL)
  AND coalesce((SELECT x.ts FROM public.metric x WHERE x.series_id = s.id ORDER BY x.ts DESC LIMIT 1) <= now() + interval '5 minutes', true)
ORDER BY m.service, s.metric_type_id, m.record, n.source, s.collector_outpost_id, s.id;

-- Each property the service stored on a component: whether its newest value is
-- dated ahead, so its rows stay, and whether every observed or calculated value
-- the component holds of it is the service's (whole), so the component's
-- series moves with nothing left behind.
CREATE TEMP TABLE record_move_property ON COMMIT DROP AS
SELECT m.id AS link, m.service, m.component, m.record, p.property_type_id, min(p.ts) AS first_at,
    max(p.ts) > now() + interval '5 minutes' AS ahead,
    NOT EXISTS (
        SELECT 1 FROM public.property o
        WHERE o.component_id = m.component AND o.property_type_id = p.property_type_id AND o.instance = ''
          AND o.provenance IN ('observed', 'calculated')
          AND (o.provenance <> 'observed' OR o.upstream_component_id IS DISTINCT FROM m.service)) AS whole
FROM record_move m
JOIN public.property p
  ON p.component_id = m.component AND p.upstream_component_id = m.service AND p.instance = '' AND p.provenance = 'observed'
GROUP BY m.id, m.service, m.component, m.record, p.property_type_id;

-- The first time each record's moved values name, over every tier a metric
-- keeps (raw samples, blocks, hourly trends), properties, events and lines.
CREATE TEMP TABLE record_first_value ON COMMIT DROP AS
SELECT m.id, min(v.ts) AS first_at
FROM record_move m
CROSS JOIN LATERAL (
    SELECT (SELECT x.ts FROM public.metric x WHERE x.series_id = s.id ORDER BY x.ts LIMIT 1) AS ts
    FROM record_move_series s WHERE s.link = m.id
    UNION ALL
    SELECT (SELECT min(b.span_start) FROM public.metric_block b WHERE b.series_id = s.id)
    FROM record_move_series s WHERE s.link = m.id
    UNION ALL
    SELECT (SELECT min(t.first_ts) FROM public.metric_trend t WHERE t.series_id = s.id)
    FROM record_move_series s WHERE s.link = m.id
    UNION ALL
    SELECT p.first_at FROM record_move_property p WHERE p.link = m.id AND NOT p.ahead
    UNION ALL
    SELECT min(e.ts) FROM public.event e
    WHERE e.component_id = m.component AND e.upstream_component_id = m.service AND e.instance = ''
      AND e.provenance = 'observed' AND e.origin = 'caught' AND e.ts <= now() + interval '5 minutes'
    UNION ALL
    SELECT min(coalesce(g.received_at, g.ts)) FROM public.log_line g
    WHERE g.component_id = m.component AND g.upstream_component_id = m.service AND g.instance = ''
      AND coalesce(g.received_at, g.ts) <= now() + interval '5 minutes'
) v
GROUP BY m.id;

UPDATE public.manages_relationship r
SET created_at = f.first_at
FROM record_first_value f
WHERE r.id = f.id AND f.first_at < r.created_at;

-- Metric series move whole: the series keeps its id, so its raw samples,
-- blocks and trends move with it, untouched.
UPDATE public.metric_series s
SET component_id = c.service,
    instance = c.record,
    source = c.source,
    upstream_component_id = NULL
FROM record_move_series c
WHERE s.id = c.id;

-- A calc rule that folds a metric over a long window keeps the hours it has
-- folded. The component no longer holds these series, so what was kept of
-- them no longer matches, as when a series is deleted
-- (calc_fold_series_gone, which only a delete runs).
INSERT INTO public.calc_fold_dirty (owner_id, type_id, hour, gen)
SELECT d.component, d.metric_type_id, '-infinity', nextval('public.calc_fold_dirty_gen')
FROM (SELECT DISTINCT component, metric_type_id FROM record_move_series ORDER BY 1, 2) d
ON CONFLICT (owner_id, type_id, hour) DO UPDATE SET gen = excluded.gen, dirtied_at = excluded.dirtied_at;

-- When each property series was last observed moves with its rows: the
-- stamp the service keeps under the record names the endpoint as observer.
INSERT INTO public.property_observed (component_id, property_type_id, instance, provenance, observer, observed_at)
SELECT m.service, o.property_type_id, m.record, o.provenance, substr(o.observer, char_length(m.service::text) + 2), o.observed_at
FROM record_move m
JOIN public.property_observed o
  ON o.component_id = m.component AND o.instance = '' AND left(o.observer, char_length(m.service::text) + 1) = m.service::text || '/'
WHERE NOT EXISTS (SELECT 1 FROM record_move_property p WHERE p.link = m.id AND p.property_type_id = o.property_type_id AND p.ahead)
ON CONFLICT (owner_id, property_type_id, instance, provenance, observer)
DO UPDATE SET observed_at = greatest(public.property_observed.observed_at, excluded.observed_at);

DELETE FROM public.property_observed o
USING record_move m
WHERE o.component_id = m.component AND o.instance = '' AND left(o.observer, char_length(m.service::text) + 1) = m.service::text || '/'
  AND NOT EXISTS (SELECT 1 FROM record_move_property p WHERE p.link = m.id AND p.property_type_id = o.property_type_id AND p.ahead);

-- The property time-in-state rollup is kept by the property table's insert
-- and delete triggers (20261204202501), which this update of the rows does not
-- run. Left alone, the component's rollup would hold the service's last value
-- for good. Where the component's series moves whole, its rollup moves with
-- it, the hours whose changes are long pruned too, with its dirty hours and
-- its ends. Where it does not, the rollup of the hours the moved values fell
-- in was folded from both, so each of those hours is marked dirty on both
-- sides, as the insert trigger marks a late value, and the next compaction
-- folds them again from the values each now holds. The mark is read the way
-- that trigger reads it, holding the compaction off until this commits.
CREATE TEMP TABLE record_state_mark ON COMMIT DROP AS
SELECT public.property_state_trend_announced() AS through;

UPDATE public.property_state_trend t
SET component_id = p.service, instance = p.record
FROM record_move_property p
WHERE p.whole AND NOT p.ahead AND t.component_id = p.component AND t.property_type_id = p.property_type_id AND t.instance = '';

UPDATE public.property_state_trend_dirty t
SET owner_id = p.service, instance = p.record
FROM record_move_property p
WHERE p.whole AND NOT p.ahead AND t.owner_id = p.component AND t.property_type_id = p.property_type_id AND t.instance = '';

UPDATE public.property_state_trend_end t
SET owner_id = p.service, instance = p.record
FROM record_move_property p
WHERE p.whole AND NOT p.ahead AND t.owner_id = p.component AND t.property_type_id = p.property_type_id AND t.instance = '';

INSERT INTO public.property_state_trend_dirty (owner_kind, owner_id, property_type_id, instance, hour)
SELECT DISTINCT 'component', side.owner_id, p.property_type_id, side.instance, date_bin('1 hour', v.ts, timestamptz '2000-01-01 00:00:00+00')
FROM record_move_property p
JOIN public.property v
  ON v.component_id = p.component AND v.upstream_component_id = p.service AND v.property_type_id = p.property_type_id
    AND v.instance = '' AND v.provenance = 'observed'
CROSS JOIN LATERAL (VALUES (p.service, p.record), (p.component, '')) side(owner_id, instance)
WHERE NOT p.whole AND NOT p.ahead AND v.ts < (SELECT through FROM record_state_mark)
ON CONFLICT DO NOTHING;

UPDATE public.property p
SET component_id = m.service,
    instance = m.record,
    source = substr(p.source, strpos(p.source, '/') + 1),
    upstream_component_id = NULL
FROM record_move_property m
WHERE NOT m.ahead AND p.component_id = m.component AND p.upstream_component_id = m.service
  AND p.property_type_id = m.property_type_id AND p.instance = '' AND p.provenance = 'observed';

-- Two services can each have moved a property off one component, leaving it
-- none. The component then held nothing from its first moved value on, which
-- an end says, so no earlier hour's value is carried past it.
INSERT INTO public.property_state_trend_end (owner_kind, owner_id, property_type_id, instance, ended_at)
SELECT 'component', p.component, p.property_type_id, '', min(p.first_at)
FROM record_move_property p
WHERE NOT p.whole AND NOT p.ahead
  AND NOT EXISTS (
      SELECT 1 FROM public.property o
      WHERE o.component_id = p.component AND o.property_type_id = p.property_type_id AND o.instance = ''
        AND o.provenance IN ('observed', 'calculated'))
GROUP BY p.component, p.property_type_id
ON CONFLICT DO NOTHING;

UPDATE public.event e
SET component_id = m.service,
    instance = m.record,
    source = substr(e.source, strpos(e.source, '/') + 1),
    upstream_component_id = NULL
FROM record_move m
WHERE e.component_id = m.component AND e.upstream_component_id = m.service AND e.instance = ''
  AND e.provenance = 'observed' AND e.origin = 'caught' AND e.ts <= now() + interval '5 minutes';

-- A log line keeps its own source: it names the channel the line came on,
-- never <service>/<endpoint>.
UPDATE public.log_line g
SET component_id = m.service,
    instance = m.record,
    upstream_component_id = NULL
FROM record_move m
WHERE g.component_id = m.component AND g.upstream_component_id = m.service AND g.instance = ''
  AND coalesce(g.received_at, g.ts) <= now() + interval '5 minutes';

-- migrate:down

DROP INDEX IF EXISTS public.metric_series_component_upstream_idx;

-- Forward-only for the rows. Rolled back, the older server finds no value missing: each
-- moved row is still stored, on the service under its record, and the older
-- server shows it on the service's page rather than the component's. Moving
-- the rows back would also need to tell them from the rows the newer server
-- wrote the same way, which nothing records.
