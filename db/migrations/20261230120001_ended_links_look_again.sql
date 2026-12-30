-- migrate:up

-- A one-time backfill (#4369). Until now a calculated value and a system rule went
-- on reading what a record said after its link ended, so an alarm may be open, or
-- missing, because of one. This writes down what each component and system with an
-- ended link has lost: an instance of a type a service gave it a value of, with no
-- link of that service left, and no value of it from anything else. What a component's own
-- endpoint read, before that endpoint was deleted, is nothing it has now. It counts
-- all the same when it is the later of the two, since an alarm may stand on it. Then it has their rules
-- look again, which the server does within seconds of starting, as
-- 20261229031935 asks for the same.
WITH ended AS (
  SELECT DISTINCT l.service, l.component_id, l.system_id, coalesce(l.component_id, l.system_id) AS owner_id FROM (
    SELECT upstream_component_id AS service, downstream_component_id AS component_id, downstream_system_id AS system_id, ended_at FROM public.manages_relationship
    UNION ALL
    SELECT upstream_component_id, NULL, downstream_system_id, ended_at FROM public.schedules_relationship
  ) l
  WHERE l.ended_at IS NOT NULL AND num_nonnulls(l.component_id, l.system_id) = 1
    AND NOT EXISTS (SELECT 1 FROM public.manages_relationship m WHERE m.ended_at IS NULL AND m.upstream_component_id = l.service
      AND coalesce(m.downstream_component_id, m.downstream_system_id) = coalesce(l.component_id, l.system_id))
    AND NOT EXISTS (SELECT 1 FROM public.schedules_relationship m WHERE m.ended_at IS NULL AND m.upstream_component_id = l.service
      AND m.downstream_system_id = l.system_id)
), transport (name) AS (
  -- An endpoint is named for its transport. Any other source is a sender's name.
  VALUES ('icmp'), ('tcp'), ('tls'), ('udp'), ('telnet'), ('ssh'), ('http'), ('https'), ('websocket'), ('wss'), ('snmp'), ('webhook')
), lost AS (
  SELECT DISTINCT e.component_id, e.system_id, e.owner_id, s.metric_type_id, NULL::uuid AS property_type_id, s.instance
  FROM ended e JOIN public.metric_series s ON s.owner_id = e.owner_id AND s.upstream_component_id = e.service AND s.provenance = 'observed'
  WHERE NOT EXISTS (SELECT 1 FROM public.metric_series o WHERE o.owner_id = s.owner_id AND o.metric_type_id = s.metric_type_id AND o.instance = s.instance
    AND o.provenance IN ('observed', 'calculated')
    AND NOT EXISTS (SELECT 1 FROM ended x WHERE x.owner_id = o.owner_id AND x.service = o.upstream_component_id)
    -- A block of samples says when it starts, so the comparison leaves its longest span.
    AND NOT (o.provenance = 'observed' AND o.upstream_component_id IS NULL AND o.source IN (SELECT name FROM transport)
      AND e.component_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM public.endpoint n WHERE n.component = e.component_id AND n.name = o.source)
      AND coalesce(greatest((SELECT max(m.ts) FROM public.metric m WHERE m.series_id = o.id),
          (SELECT max(b.span_start) + interval '168 hours' FROM public.metric_block b WHERE b.series_id = o.id)), '-infinity')
        < greatest((SELECT max(m.ts) FROM public.metric m WHERE m.series_id = s.id),
          (SELECT max(b.span_start) FROM public.metric_block b WHERE b.series_id = s.id))))
  UNION
  SELECT DISTINCT e.component_id, e.system_id, e.owner_id, NULL::uuid, s.property_type_id, s.instance
  FROM ended e JOIN public.property_observed s ON s.owner_id = e.owner_id AND s.provenance = 'observed' AND s.observer LIKE e.service::text || '/%'
  WHERE NOT EXISTS (SELECT 1 FROM public.property o WHERE (o.component_id = e.component_id OR o.system_id = e.system_id) AND o.property_type_id = s.property_type_id AND o.instance = s.instance
    AND o.provenance IN ('observed', 'calculated')
    AND NOT EXISTS (SELECT 1 FROM ended x WHERE x.owner_id = e.owner_id AND x.service = o.upstream_component_id)
    AND NOT (o.provenance = 'observed' AND o.upstream_component_id IS NULL AND o.source IN (SELECT name FROM transport)
      AND e.component_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM public.endpoint n WHERE n.component = e.component_id AND n.name = o.source)
      AND o.ts < (SELECT max(m.ts) FROM public.property m WHERE m.component_id = e.component_id AND m.property_type_id = s.property_type_id AND m.instance = s.instance
        AND m.upstream_component_id = e.service)))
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
