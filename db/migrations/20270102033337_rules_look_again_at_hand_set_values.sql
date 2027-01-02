-- migrate:up
-- #4549: a value set by hand before this upgrade ran no rule, and setting the
-- same value again writes nothing. Each component and system with one that
-- stands is written down for its rules to look again (record_value_move, the
-- 'rules' lane), one row an owner, and the server evaluates a few at a time
-- once it is up.
--
-- A value stands when the newest declared row of the property is not the null
-- a clear writes. property_declared_idx and property_system_declared_idx are
-- walked from one owner's property to the next, one probe each, so a value set
-- a thousand times is read once.
INSERT INTO public.record_value_move (lane, component_id)
WITH RECURSIVE hand(owner, property, value) AS (
  (SELECT p.component_id, p.property_type_id, p.value FROM public.property p
    WHERE p.component_id IS NOT NULL AND p.provenance = 'declared' AND p.instance = ''
    ORDER BY p.component_id, p.property_type_id, p.id DESC LIMIT 1)
  UNION ALL
  SELECT n.* FROM hand h CROSS JOIN LATERAL (
    SELECT p.component_id, p.property_type_id, p.value FROM public.property p
    WHERE p.component_id IS NOT NULL AND p.provenance = 'declared' AND p.instance = ''
      AND (p.component_id, p.property_type_id) > (h.owner, h.property)
    ORDER BY p.component_id, p.property_type_id, p.id DESC LIMIT 1) n
)
SELECT DISTINCT 'rules', h.owner FROM hand h
WHERE h.value <> 'null'::jsonb
  AND NOT EXISTS (SELECT 1 FROM public.record_value_move m WHERE m.lane = 'rules' AND coalesce(m.component_id, m.system_id) = h.owner);

INSERT INTO public.record_value_move (lane, system_id)
WITH RECURSIVE hand(owner, property, value) AS (
  (SELECT p.system_id, p.property_type_id, p.value FROM public.property p
    WHERE p.system_id IS NOT NULL AND p.provenance = 'declared' AND p.instance = ''
    ORDER BY p.system_id, p.property_type_id, p.id DESC LIMIT 1)
  UNION ALL
  SELECT n.* FROM hand h CROSS JOIN LATERAL (
    SELECT p.system_id, p.property_type_id, p.value FROM public.property p
    WHERE p.system_id IS NOT NULL AND p.provenance = 'declared' AND p.instance = ''
      AND (p.system_id, p.property_type_id) > (h.owner, h.property)
    ORDER BY p.system_id, p.property_type_id, p.id DESC LIMIT 1) n
)
SELECT DISTINCT 'rules', h.owner FROM hand h
WHERE h.value <> 'null'::jsonb
  AND NOT EXISTS (SELECT 1 FROM public.record_value_move m WHERE m.lane = 'rules' AND coalesce(m.component_id, m.system_id) = h.owner);

-- migrate:down

-- Nothing to take back: a look changes nothing that is right already.
SELECT 1;
