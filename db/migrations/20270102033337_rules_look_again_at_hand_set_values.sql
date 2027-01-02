-- migrate:up
-- #4549: before this upgrade, setting or clearing a value by hand ran no rule,
-- and setting the same value again writes nothing. Rules also used to read a
-- command's intended value. So each component and system that has a value of a
-- whole property set by hand, standing or cleared, and each component with an
-- intended value, is written down for its rules to look again
-- (record_value_move, the 'rules' lane), one row an owner. The server
-- evaluates a few at a time once it is up, and a look changes nothing that is
-- right already.
--
-- Each walk steps from one owner to the next along its partial index
-- (property_declared_idx, property_system_declared_idx, property_intended_idx),
-- one probe an owner, so no history is read.
INSERT INTO public.record_value_move (lane, component_id)
WITH RECURSIVE hand(owner) AS (
  (SELECT p.component_id FROM public.property p
    WHERE p.component_id IS NOT NULL AND p.provenance = 'declared' AND p.instance = ''
    ORDER BY p.component_id LIMIT 1)
  UNION ALL
  SELECT (SELECT p.component_id FROM public.property p
      WHERE p.component_id > h.owner AND p.provenance = 'declared' AND p.instance = ''
      ORDER BY p.component_id LIMIT 1)
    FROM hand h WHERE h.owner IS NOT NULL
), told(owner) AS (
  (SELECT p.component_id FROM public.property p
    WHERE p.component_id IS NOT NULL AND p.provenance = 'intended'
    ORDER BY p.component_id LIMIT 1)
  UNION ALL
  SELECT (SELECT p.component_id FROM public.property p
      WHERE p.component_id > t.owner AND p.provenance = 'intended'
      ORDER BY p.component_id LIMIT 1)
    FROM told t WHERE t.owner IS NOT NULL
)
SELECT 'rules', o.owner FROM (SELECT owner FROM hand UNION SELECT owner FROM told) o
WHERE o.owner IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM public.record_value_move m WHERE m.lane = 'rules' AND coalesce(m.component_id, m.system_id) = o.owner);

INSERT INTO public.record_value_move (lane, system_id)
WITH RECURSIVE hand(owner) AS (
  (SELECT p.system_id FROM public.property p
    WHERE p.system_id IS NOT NULL AND p.provenance = 'declared' AND p.instance = ''
    ORDER BY p.system_id LIMIT 1)
  UNION ALL
  SELECT (SELECT p.system_id FROM public.property p
      WHERE p.system_id > h.owner AND p.provenance = 'declared' AND p.instance = ''
      ORDER BY p.system_id LIMIT 1)
    FROM hand h WHERE h.owner IS NOT NULL
)
SELECT 'rules', h.owner FROM hand h
WHERE h.owner IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM public.record_value_move m WHERE m.lane = 'rules' AND coalesce(m.component_id, m.system_id) = h.owner);

-- migrate:down

-- Nothing to take back: a look changes nothing that is right already.
SELECT 1;
