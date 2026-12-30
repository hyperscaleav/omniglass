-- migrate:up

-- A one-time backfill (#4369). Until now a calculated value and a system rule went
-- on reading what a record said after its link ended, so an alarm may be open, or
-- missing, because of one. This writes down what each component and system with an
-- ended link has lost: an instance of a type that service gave it a value of, where no
-- value it has of that still stands. A service's value stands while the record it
-- names is linked. One that names no record stands while the service has a link there
-- that was made before it. So a record that is still linked and never said the value
-- does not hide the loss. What a component's own
-- endpoint read, before that endpoint was deleted, is nothing it has now. It counts
-- all the same when it was seen the later of the two, since an alarm may stand on it. Then it has their rules
-- look again, which the server does within seconds of starting, as
-- 20261229031935 asks for the same.
CREATE TEMPORARY TABLE ended_link ON COMMIT DROP AS
SELECT DISTINCT l.service, l.component_id, l.system_id, coalesce(l.component_id, l.system_id) AS owner_id FROM (
  SELECT upstream_component_id AS service, downstream_component_id AS component_id, downstream_system_id AS system_id, ended_at FROM public.manages_relationship
  UNION ALL
  SELECT upstream_component_id, NULL, downstream_system_id, ended_at FROM public.schedules_relationship
) l
WHERE l.ended_at IS NOT NULL AND num_nonnulls(l.component_id, l.system_id) = 1;

-- The links those owners still have, each with its record. Indexed, since it is
-- read once for each value: a big install has thousands of them.
CREATE TEMPORARY TABLE live_link ON COMMIT DROP AS
SELECT l.owner_id, l.service, l.created_at, r.id AS record_id FROM (
  SELECT upstream_component_id AS service, key_id, value, coalesce(downstream_component_id, downstream_system_id) AS owner_id, created_at, ended_at FROM public.manages_relationship
  UNION ALL
  SELECT upstream_component_id, key_id, value, downstream_system_id, created_at, ended_at FROM public.schedules_relationship
) l
LEFT JOIN public.service_record r ON r.service_id = l.service AND r.key_id = l.key_id AND r.value = l.value
WHERE l.ended_at IS NULL AND l.owner_id IN (SELECT owner_id FROM ended_link);
CREATE INDEX ON live_link (owner_id, service);
ANALYZE ended_link;
ANALYZE live_link;

WITH transport (name) AS (
  -- An endpoint is named for its transport. Any other source is a sender's name.
  VALUES ('icmp'), ('tcp'), ('tls'), ('udp'), ('telnet'), ('ssh'), ('http'), ('https'), ('websocket'), ('wss'), ('snmp'), ('webhook')
), lost AS (
  SELECT DISTINCT e.component_id, e.system_id, e.owner_id, s.metric_type_id, NULL::uuid AS property_type_id, s.instance
  FROM ended_link e JOIN public.metric_series s ON s.owner_id = e.owner_id AND s.upstream_component_id = e.service AND s.provenance = 'observed'
  WHERE NOT EXISTS (SELECT 1 FROM public.metric_series o WHERE o.owner_id = s.owner_id AND o.metric_type_id = s.metric_type_id AND o.instance = s.instance
    AND o.provenance IN ('observed', 'calculated')
    -- A block of samples says when it starts, so each comparison leaves its longest span.
    AND (o.upstream_component_id IS NULL OR EXISTS (SELECT 1 FROM live_link x WHERE x.owner_id = o.owner_id AND x.service = o.upstream_component_id
      AND (x.record_id = o.record_id OR (o.record_id IS NULL
        AND x.created_at <= greatest((SELECT max(m.ts) FROM public.metric m WHERE m.series_id = o.id),
          (SELECT max(b.span_start) + interval '168 hours' FROM public.metric_block b WHERE b.series_id = o.id))))))
    AND NOT (o.provenance = 'observed' AND o.upstream_component_id IS NULL AND o.source IN (SELECT name FROM transport)
      AND e.component_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM public.endpoint n WHERE n.component = e.component_id AND n.name = o.source)
      AND coalesce(greatest((SELECT max(m.ts) FROM public.metric m WHERE m.series_id = o.id),
          (SELECT max(b.span_start) + interval '168 hours' FROM public.metric_block b WHERE b.series_id = o.id)), '-infinity')
        < greatest((SELECT max(m.ts) FROM public.metric m WHERE m.series_id = s.id),
          (SELECT max(b.span_start) FROM public.metric_block b WHERE b.series_id = s.id))))
  UNION
  SELECT DISTINCT e.component_id, e.system_id, e.owner_id, NULL::uuid, s.property_type_id, s.instance
  FROM ended_link e JOIN public.property_observed s ON s.owner_id = e.owner_id AND s.provenance = 'observed' AND s.observer LIKE e.service::text || '/%'
  WHERE NOT EXISTS (SELECT 1 FROM public.property o WHERE (o.component_id = e.component_id OR o.system_id = e.system_id) AND o.property_type_id = s.property_type_id AND o.instance = s.instance
    AND o.provenance IN ('observed', 'calculated')
    AND (o.upstream_component_id IS NULL OR EXISTS (SELECT 1 FROM live_link x WHERE x.owner_id = e.owner_id AND x.service = o.upstream_component_id
      AND (x.record_id = o.record_id OR (o.record_id IS NULL AND x.created_at <= o.ts))))
    AND NOT (o.provenance = 'observed' AND o.upstream_component_id IS NULL AND o.source IN (SELECT name FROM transport)
      AND e.component_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM public.endpoint n WHERE n.component = e.component_id AND n.name = o.source)
      -- A row says when its value was first written. When it was last seen is beside it.
      AND greatest(o.ts, (SELECT t.observed_at FROM public.property_observed t WHERE t.owner_id = e.owner_id AND t.property_type_id = s.property_type_id
          AND t.instance = s.instance AND t.provenance = 'observed' AND t.observer = o.source))
        < greatest(s.observed_at, (SELECT max(m.ts) FROM public.property m WHERE m.component_id = e.component_id AND m.property_type_id = s.property_type_id
          AND m.instance = s.instance AND m.upstream_component_id = e.service))))
)
INSERT INTO public.value_lost (component_id, system_id, metric_type_id, property_type_id, instance, said_at)
SELECT component_id, system_id, metric_type_id, property_type_id, instance, now() FROM lost
ON CONFLICT (owner_id, type_id, instance) DO NOTHING;

INSERT INTO public.record_value_move (lane, component_id, system_id)
SELECT 'rules', l.component_id, l.system_id FROM (
  SELECT downstream_component_id AS component_id, downstream_system_id AS system_id FROM public.manages_relationship WHERE ended_at IS NOT NULL
  UNION
  SELECT NULL, downstream_system_id FROM public.schedules_relationship WHERE ended_at IS NOT NULL
) l
WHERE num_nonnulls(l.component_id, l.system_id) = 1
  AND NOT EXISTS (SELECT 1 FROM public.record_value_move m WHERE m.lane = 'rules' AND coalesce(m.component_id, m.system_id) = coalesce(l.component_id, l.system_id));

-- migrate:down

-- Nothing to take back: a look changes nothing that is right already.
SELECT 1;
