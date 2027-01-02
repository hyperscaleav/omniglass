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
--
-- A component is also written down when an event rule still holds something on
-- a value no rule reads now: one cleared by hand before this upgrade, which ran
-- no rule, or a command's intended value, which rules used to read. The look
-- lets go of it unless something reported still holds it. Only event rules
-- read either before, so only components are asked.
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
), held(rule_id, component_id, instance) AS (
  SELECT rule_id, component_id, instance FROM public.component_event_rule_firing
  UNION
  SELECT rule_id, component_id, instance FROM public.component_event_rule_state
  UNION
  -- A rule's open alarm names its instance after the second colon of its key.
  SELECT a.raised_by_rule_id, a.component_id,
    CASE WHEN strpos(substr(a.dedup_key, 6), ':') = 0 THEN ''
      ELSE substr(substr(a.dedup_key, 6), strpos(substr(a.dedup_key, 6), ':') + 1) END
    FROM public.alarm a
    WHERE a.cleared_at IS NULL AND a.raised_by_rule_id IS NOT NULL AND a.component_id IS NOT NULL
      AND a.dedup_key LIKE 'rule:%'
), unread AS (
  SELECT k.component_id FROM held k
  JOIN public.component_event_rule r ON r.id = k.rule_id AND r.sample_lane = 'property'
  JOIN public.property_type t ON t.name = r.sample_key
  -- Two probes, property_declared_idx and property_intended_idx, however long
  -- the series' history is.
  WHERE k.instance = '' AND EXISTS (SELECT 1 FROM public.property p
      WHERE p.component_id = k.component_id AND p.property_type_id = t.id AND p.instance = '' AND p.provenance = 'declared')
    OR EXISTS (SELECT 1 FROM public.property p
      WHERE p.component_id = k.component_id AND p.property_type_id = t.id AND p.instance = k.instance AND p.provenance = 'intended')
)
SELECT 'rules', o.owner FROM (
  SELECT h.owner FROM hand h WHERE h.value <> 'null'::jsonb
  UNION
  SELECT u.component_id FROM unread u
) o
WHERE NOT EXISTS (SELECT 1 FROM public.record_value_move m WHERE m.lane = 'rules' AND coalesce(m.component_id, m.system_id) = o.owner);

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
