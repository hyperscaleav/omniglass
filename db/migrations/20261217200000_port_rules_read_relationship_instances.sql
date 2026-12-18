-- migrate:up

-- A rule reads the instances of a component that relationships are on as
-- component.relationship_instances.<type> (#3634, ADR-2895). Until now there
-- was one list, component.dependent_ports, the ports that a path dependency
-- named. Those dependencies are connection relationships now, so each stored
-- expression that names the old list reads
-- component.relationship_instances.connection: the rule's own criteria, and
-- those a binding puts in their place.
--
-- The list holds the same ports, so nothing the rules hold is touched: a
-- firing, its open alarm and a streak in progress carry on. updated_at stays,
-- because the rule still says what it said. The rule's version goes up, as it
-- does for every change of its text.
--
-- Safe to run again: a rewritten expression no longer names the old list.
CREATE OR REPLACE FUNCTION pg_temp.og_instances_expr(c jsonb) RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
  SELECT CASE WHEN c ? 'expr' THEN jsonb_set(c, '{expr}', to_jsonb(
      regexp_replace(
        regexp_replace(c->>'expr', '(\?\.)?\[\s*(["''])dependent_ports\2\s*\]', '.relationship_instances.connection', 'g'),
        '(\??\.)\s*dependent_ports\M', '\1relationship_instances\1connection', 'g')))
    ELSE c END
$$;

UPDATE public.component_event_rule r
SET fire_criteria = pg_temp.og_instances_expr(r.fire_criteria),
    clear_criteria = pg_temp.og_instances_expr(r.clear_criteria),
    version = r.version + 1
WHERE r.fire_criteria IS DISTINCT FROM pg_temp.og_instances_expr(r.fire_criteria)
   OR r.clear_criteria IS DISTINCT FROM pg_temp.og_instances_expr(r.clear_criteria);

UPDATE public.component_event_rule_binding b
SET fire_criteria = pg_temp.og_instances_expr(b.fire_criteria),
    clear_criteria = pg_temp.og_instances_expr(b.clear_criteria)
WHERE b.fire_criteria IS DISTINCT FROM pg_temp.og_instances_expr(b.fire_criteria)
   OR b.clear_criteria IS DISTINCT FROM pg_temp.og_instances_expr(b.clear_criteria);

DROP FUNCTION pg_temp.og_instances_expr(jsonb);

-- migrate:down

-- The connection list goes back under its old name. A rule that names another
-- type's list has nothing to go back to: it is left, and reads as one whose
-- criteria do not compile until it is edited.
CREATE OR REPLACE FUNCTION pg_temp.og_ports_expr(c jsonb) RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
  SELECT CASE WHEN c ? 'expr' THEN jsonb_set(c, '{expr}', to_jsonb(
      regexp_replace(c->>'expr', '(\??\.)\s*relationship_instances\s*\??\.\s*connection\M', '\1dependent_ports', 'g')))
    ELSE c END
$$;

UPDATE public.component_event_rule r
SET fire_criteria = pg_temp.og_ports_expr(r.fire_criteria),
    clear_criteria = pg_temp.og_ports_expr(r.clear_criteria),
    version = r.version + 1
WHERE r.fire_criteria IS DISTINCT FROM pg_temp.og_ports_expr(r.fire_criteria)
   OR r.clear_criteria IS DISTINCT FROM pg_temp.og_ports_expr(r.clear_criteria);

UPDATE public.component_event_rule_binding b
SET fire_criteria = pg_temp.og_ports_expr(b.fire_criteria),
    clear_criteria = pg_temp.og_ports_expr(b.clear_criteria)
WHERE b.fire_criteria IS DISTINCT FROM pg_temp.og_ports_expr(b.fire_criteria)
   OR b.clear_criteria IS DISTINCT FROM pg_temp.og_ports_expr(b.clear_criteria);

DROP FUNCTION pg_temp.og_ports_expr(jsonb);
