-- migrate:up

-- A system inside another keeps its own location, tags, variables and service
-- hours (#4569). Each one it took from a system around it is written on it once,
-- the nearest system winning, so nothing about it changes. A value it already
-- has is left alone, and a value a location holds is not copied. Every write is
-- in the audit log, and a second run finds nothing to write.

DROP TABLE IF EXISTS inner_above;
CREATE TEMPORARY TABLE inner_above ON COMMIT DROP AS
WITH RECURSIVE up(system_id, above_id, depth) AS (
  SELECT id, parent_id, 1 FROM public.system WHERE parent_id IS NOT NULL
  UNION ALL
  SELECT up.system_id, s.parent_id, up.depth + 1
  FROM up JOIN public.system s ON s.id = up.above_id
  WHERE s.parent_id IS NOT NULL
) CYCLE above_id SET looped USING path
SELECT system_id, above_id, depth FROM up WHERE NOT looped AND above_id <> system_id;

-- Tags that pass down, the nearest system's value of each.
WITH taken AS (
  SELECT DISTINCT ON (a.system_id, b.tag_id) a.system_id, b.tag_id, b.value, a.above_id, t.name
  FROM inner_above a
  JOIN public.tag_binding b ON b.owner_kind = 'system' AND b.system_id = a.above_id
  JOIN public.tag t ON t.id = b.tag_id AND t.propagates
  WHERE NOT EXISTS (SELECT 1 FROM public.tag_binding own
    WHERE own.owner_kind = 'system' AND own.system_id = a.system_id AND own.tag_id = b.tag_id)
  ORDER BY a.system_id, b.tag_id, a.depth
), written AS (
  INSERT INTO public.tag_binding (tag_id, owner_kind, system_id, value)
  SELECT tag_id, 'system', system_id, value FROM taken
)
INSERT INTO public.audit_log (verb, resource, resource_id, new)
SELECT 'update', 'system', k.system_id::text, jsonb_build_object('upgrade', 'inner-systems-stand-alone',
  'what', 'tag', 'name', k.name, 'value', k.value, 'from', k.above_id, 'from_name', s.name)
FROM taken k JOIN public.system s ON s.id = k.above_id;

-- Variables, the nearest system's value of each name.
WITH taken AS (
  SELECT DISTINCT ON (a.system_id, v.name) a.system_id, v.name, v.label, v.value_type, v.value, a.above_id
  FROM inner_above a
  JOIN public.variable v ON v.owner_kind = 'system' AND v.system_id = a.above_id
  WHERE NOT EXISTS (SELECT 1 FROM public.variable own
    WHERE own.owner_kind = 'system' AND own.system_id = a.system_id AND own.name = v.name)
  ORDER BY a.system_id, v.name, a.depth
), written AS (
  INSERT INTO public.variable (name, label, value_type, owner_kind, system_id, value)
  SELECT name, label, value_type, 'system', system_id, value FROM taken
)
INSERT INTO public.audit_log (verb, resource, resource_id, new)
SELECT 'update', 'system', k.system_id::text, jsonb_build_object('upgrade', 'inner-systems-stand-alone',
  'what', 'variable', 'name', k.name, 'value', k.value, 'from', k.above_id, 'from_name', s.name)
FROM taken k JOIN public.system s ON s.id = k.above_id;

-- Service hours, the nearest system's.
WITH taken AS (
  SELECT DISTINCT ON (a.system_id) a.system_id, h.schedule_id, a.above_id
  FROM inner_above a
  JOIN public.service_hours h ON h.owner_kind = 'system' AND h.system_id = a.above_id
  WHERE NOT EXISTS (SELECT 1 FROM public.service_hours own WHERE own.system_id = a.system_id)
  ORDER BY a.system_id, a.depth
), written AS (
  INSERT INTO public.service_hours (owner_kind, system_id, schedule_id)
  SELECT 'system', system_id, schedule_id FROM taken
)
INSERT INTO public.audit_log (verb, resource, resource_id, new)
SELECT 'update', 'system', k.system_id::text, jsonb_build_object('upgrade', 'inner-systems-stand-alone',
  'what', 'service_hours', 'value', sc.name, 'from', k.above_id, 'from_name', s.name)
FROM taken k JOIN public.system s ON s.id = k.above_id JOIN public.schedule sc ON sc.id = k.schedule_id;

-- A location used to count a system inside another even with the outer one
-- there (#4061). The rollup is the server's to run, so the locations that may
-- have recorded it are listed here, and the next boot works them out again.
CREATE TABLE IF NOT EXISTS public.location_health_recount_due (
    location_id uuid NOT NULL PRIMARY KEY
);

INSERT INTO public.location_health_recount_due (location_id)
SELECT DISTINCT s.location_id FROM public.system s
WHERE s.location_id IS NOT NULL
  AND (s.parent_id IS NOT NULL OR EXISTS (SELECT 1 FROM public.membership_relationship m
    WHERE m.upstream_system_id = s.id AND m.ended_at IS NULL))
ON CONFLICT (location_id) DO NOTHING;

-- The location it is shown at today: that of the nearest system around it that
-- has one. A system with none above it stays without.
DROP TABLE IF EXISTS inner_placed;
CREATE TEMPORARY TABLE inner_placed ON COMMIT DROP AS
SELECT DISTINCT ON (a.system_id) a.system_id, s.location_id, s.id AS above_id
FROM inner_above a
JOIN public.system i ON i.id = a.system_id AND i.location_id IS NULL
JOIN public.system s ON s.id = a.above_id AND s.location_id IS NOT NULL
ORDER BY a.system_id, a.depth;

UPDATE public.system s SET location_id = p.location_id, updated_at = now()
FROM inner_placed p WHERE s.id = p.system_id;

INSERT INTO public.audit_log (verb, resource, resource_id, old, new)
SELECT 'update', 'system', p.system_id::text, jsonb_build_object('location_id', NULL),
  jsonb_build_object('upgrade', 'inner-systems-stand-alone', 'what', 'location',
    'value', l.name, 'location_id', p.location_id, 'from', p.above_id, 'from_name', s.name)
FROM inner_placed p
JOIN public.location l ON l.id = p.location_id
JOIN public.system s ON s.id = p.above_id;

-- A system given a location here now takes the tags and variables that location
-- holds, which it did not before. Each one that changes what it has is logged,
-- with the platform value it replaces.
WITH RECURSIVE at(system_id, location_id, depth) AS (
  SELECT system_id, location_id, 0 FROM inner_placed
  UNION ALL
  SELECT at.system_id, l.parent_id, at.depth + 1
  FROM at JOIN public.location l ON l.id = at.location_id
  WHERE l.parent_id IS NOT NULL
), gained_tags AS (
  SELECT DISTINCT ON (at.system_id, b.tag_id) at.system_id, b.tag_id, t.name, b.value, l.id AS from_id, l.name AS from_name
  FROM at
  JOIN public.tag_binding b ON b.owner_kind = 'location' AND b.location_id = at.location_id
  JOIN public.tag t ON t.id = b.tag_id AND t.propagates
  JOIN public.location l ON l.id = at.location_id
  WHERE NOT EXISTS (SELECT 1 FROM public.tag_binding own
    WHERE own.owner_kind = 'system' AND own.system_id = at.system_id AND own.tag_id = b.tag_id)
  ORDER BY at.system_id, b.tag_id, at.depth
), gained_variables AS (
  SELECT DISTINCT ON (at.system_id, v.name) at.system_id, v.name, v.value, l.id AS from_id, l.name AS from_name
  FROM at
  JOIN public.variable v ON v.owner_kind = 'location' AND v.location_id = at.location_id
  JOIN public.location l ON l.id = at.location_id
  WHERE NOT EXISTS (SELECT 1 FROM public.variable own
    WHERE own.owner_kind = 'system' AND own.system_id = at.system_id AND own.name = v.name)
  ORDER BY at.system_id, v.name, at.depth
)
INSERT INTO public.audit_log (verb, resource, resource_id, old, new)
SELECT 'update', 'system', g.system_id::text,
  CASE WHEN p.value IS NOT NULL THEN jsonb_build_object('value', p.value) END,
  jsonb_build_object('upgrade', 'inner-systems-stand-alone', 'what', 'location_tag',
    'name', g.name, 'value', g.value, 'from', g.from_id, 'from_name', g.from_name)
FROM gained_tags g
LEFT JOIN public.tag_binding p ON p.owner_kind = 'platform' AND p.tag_id = g.tag_id
WHERE p.value IS DISTINCT FROM g.value
UNION ALL
SELECT 'update', 'system', g.system_id::text,
  CASE WHEN p.value IS NOT NULL THEN jsonb_build_object('value', p.value) END,
  jsonb_build_object('upgrade', 'inner-systems-stand-alone', 'what', 'location_variable',
    'name', g.name, 'value', g.value, 'from', g.from_id, 'from_name', g.from_name)
FROM gained_variables g
LEFT JOIN public.variable p ON p.owner_kind = 'platform' AND p.name = g.name
WHERE p.value IS DISTINCT FROM g.value;

-- A system placed here may now read another value of a variable, from its
-- location. Its rules that read one are marked to run again, as a move marks
-- them.
INSERT INTO public.system_event_rule_due (system_id, by_change)
SELECT s.id, true FROM inner_placed p JOIN public.system s ON s.id = p.system_id
WHERE EXISTS (SELECT 1 FROM public.system_event_rule_binding b
    WHERE b.platform OR b.system_id = s.id OR b.standard_id = s.standard_id)
  OR EXISTS (SELECT 1 FROM public.system_event_rule_firing f WHERE f.system_id = s.id);

INSERT INTO public.system_calc_rule_pending (rule_id, system_id)
SELECT r.id, s.id FROM inner_placed p
JOIN public.system s ON s.id = p.system_id
JOIN public.system_calc_rule r ON r.enabled
WHERE EXISTS (SELECT 1 FROM public.system_calc_rule_variable_read v WHERE v.rule_id = r.id)
  AND EXISTS (SELECT 1 FROM public.system_calc_rule_binding b
    WHERE b.rule_id = r.id AND (b.system_id = s.id OR b.standard_id = s.standard_id))
ON CONFLICT ON CONSTRAINT system_calc_rule_pending_key DO NOTHING;

-- migrate:down

DROP TABLE IF EXISTS public.location_health_recount_due;

-- What the upgrade wrote stays: each value is the system's own, and the audit
-- log says where it came from.
