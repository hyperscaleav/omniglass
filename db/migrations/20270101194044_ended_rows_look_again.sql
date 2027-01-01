-- migrate:up

-- A one-time backfill (#4548). Until now a calculated value and a system rule
-- went on reading what a table row said after the row ended, so an alarm may be
-- open because of one. This writes down what each component has lost with its
-- ended rows: a type at an instance that a row's endpoint read and nothing
-- gives now. A row of another table that is not ended still gives it. So does
-- a value whose record is still linked, and that something the component has
-- now still reports. The loss has no time yet, so the server runs the rules
-- within seconds of starting, and sets it.
WITH transport (name) AS (
  -- An endpoint is named for its transport. Any other source is a sender's name.
  VALUES ('icmp'), ('tcp'), ('tls'), ('udp'), ('telnet'), ('ssh'), ('http'), ('https'), ('websocket'), ('wss'), ('snmp'), ('webhook')
), ended AS (
  SELECT DISTINCT e.component AS component_id, e.name AS source, ti.instance
  FROM public.table_instance ti JOIN public.endpoint e ON e.id = ti.endpoint_id
  WHERE ti.ended_at IS NOT NULL AND e.component IS NOT NULL
), had AS (
  SELECT x.component_id, s.metric_type_id, NULL::uuid AS property_type_id, x.instance, k.name AS key
  FROM ended x
  JOIN public.metric_series s ON s.owner_id = x.component_id AND s.owner_kind = 'component' AND s.instance = x.instance
    AND s.source = x.source AND s.provenance = 'observed' AND s.upstream_component_id IS NULL
  JOIN public.metric_type k ON k.id = s.metric_type_id
  UNION
  SELECT x.component_id, NULL::uuid, o.property_type_id, x.instance, k.name
  FROM ended x
  JOIN public.property_observed o ON o.owner_id = x.component_id AND o.instance = x.instance AND o.observer = x.source AND o.provenance = 'observed'
  JOIN public.property_type k ON k.id = o.property_type_id
), unheld AS (
  SELECT h.* FROM had h
  WHERE NOT EXISTS (SELECT 1 FROM public.endpoint e
    JOIN public.table_instance ti ON ti.endpoint_id = e.id AND ti.instance = h.instance AND ti.ended_at IS NULL
    JOIN public.driver d ON d.id = e.driver_id
    WHERE e.component = h.component_id
      AND jsonb_path_exists(d.spec, '$.polls[*] ? (@.name == $f).emits[*] ? (@.name == $k)', jsonb_build_object('f', ti.function_name, 'k', h.key)))
), lost AS (
  SELECT u.component_id, u.metric_type_id, u.property_type_id, u.instance FROM unheld u
  -- No stored value of the type that still counts and that something still
  -- reports. A property row is kept for every change, so only these are asked:
  -- each observer's newest row, its newest for each record still linked, and
  -- the newest calculated one. No index is by observer, so finding the
  -- observers reads the history, but asks nothing of each row.
  WHERE NOT EXISTS (
    SELECT 1 FROM (
      SELECT s.provenance, s.source, s.upstream_component_id AS service, s.record_id,
        -- A block of samples says when it starts, so it is given its longest span.
        greatest((SELECT max(m.ts) FROM public.metric m WHERE m.series_id = s.id),
          (SELECT max(b.span_start) + interval '168 hours' FROM public.metric_block b WHERE b.series_id = s.id)) AS ts
      FROM public.metric_series s
      WHERE s.owner_id = u.component_id AND s.metric_type_id = u.metric_type_id AND s.instance = u.instance
      UNION ALL
      SELECT n.provenance, n.source, n.upstream_component_id, n.record_id, n.ts
      FROM (
        WITH RECURSIVE src (source) AS (
          (SELECT x.source FROM public.property x
            WHERE x.component_id = u.component_id AND x.property_type_id = u.property_type_id AND x.instance = u.instance
              AND x.provenance = 'observed'
            ORDER BY x.source LIMIT 1)
          UNION ALL
          SELECT nx.source FROM src CROSS JOIN LATERAL (SELECT x.source FROM public.property x
            WHERE x.component_id = u.component_id AND x.property_type_id = u.property_type_id AND x.instance = u.instance
              AND x.provenance = 'observed' AND x.source > src.source
            ORDER BY x.source LIMIT 1) nx
        )
        SELECT t.* FROM src CROSS JOIN LATERAL (SELECT p.provenance, p.source, p.upstream_component_id, p.record_id, p.ts
          FROM public.property p
          WHERE p.component_id = u.component_id AND p.property_type_id = u.property_type_id AND p.instance = u.instance
            AND p.provenance = 'observed' AND p.source = src.source
          ORDER BY p.ts DESC, p.id DESC LIMIT 1) t
        UNION ALL
        SELECT t.* FROM src
        CROSS JOIN public.manages_relationship l
        JOIN public.service_record r ON r.service_id = l.upstream_component_id AND r.key_id = l.key_id AND r.value = l.value
        CROSS JOIN LATERAL (SELECT p.provenance, p.source, p.upstream_component_id, p.record_id, p.ts
          FROM public.property p
          WHERE p.record_id = r.id AND p.component_id = u.component_id AND p.property_type_id = u.property_type_id
            AND p.instance = u.instance AND p.provenance = 'observed' AND p.source = src.source
          ORDER BY p.ts DESC, p.id DESC LIMIT 1) t
        WHERE l.ended_at IS NULL AND l.downstream_component_id = u.component_id
      ) n
      UNION ALL
      (SELECT p.provenance, p.source, p.upstream_component_id, p.record_id, p.ts
        FROM public.property p
        WHERE p.component_id = u.component_id AND p.property_type_id = u.property_type_id AND p.instance = u.instance
          AND p.provenance = 'calculated'
        ORDER BY p.ts DESC, p.id DESC LIMIT 1)
    ) o, LATERAL (SELECT regexp_replace(o.source, '^.*/', '') AS name) n
    WHERE o.provenance IN ('observed', 'calculated') AND o.ts IS NOT NULL
      AND (o.service IS NULL OR EXISTS (SELECT 1 FROM public.manages_relationship l
        WHERE l.ended_at IS NULL AND l.upstream_component_id = o.service AND l.downstream_component_id = u.component_id
          AND ((o.record_id IS NULL AND l.created_at <= o.ts) OR EXISTS (SELECT 1 FROM public.service_record r
            WHERE r.id = o.record_id AND r.key_id = l.key_id AND r.value = l.value))))
      AND (o.provenance <> 'observed' OR n.name NOT IN (SELECT name FROM transport)
        OR EXISTS (SELECT 1 FROM public.endpoint e
          WHERE e.component = coalesce(o.service, u.component_id) AND e.name = n.name
            AND (e.driver_id IS NULL OR EXISTS (SELECT 1 FROM public.driver d WHERE d.id = e.driver_id
              AND (jsonb_path_exists(d.spec, '$.polls[*].emits[*] ? (@.name == $n)', jsonb_build_object('n', u.key || '[' || u.instance || ']'))
                OR jsonb_path_exists(d.spec, '$.listeners[*].emits[*] ? (@.name == $n)', jsonb_build_object('n', u.key || '[' || u.instance || ']'))
                -- A table whose rows have a record key keeps their last values.
                OR jsonb_path_exists(d.spec, '$.polls[*] ? (exists(@.record_key) && exists(@.instance)).emits[*] ? (@.name == $k)',
                  jsonb_build_object('k', u.key))))))))
)
INSERT INTO public.value_lost (component_id, metric_type_id, property_type_id, instance, said_at)
SELECT component_id, metric_type_id, property_type_id, instance, now() FROM lost
ON CONFLICT (owner_id, type_id, instance) DO NOTHING;

-- migrate:down

-- Nothing to take back: a look changes nothing that is right already.
SELECT 1;
