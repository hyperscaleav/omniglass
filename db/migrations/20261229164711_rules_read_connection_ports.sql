-- migrate:up

-- #4165: a rule reads the ports a network link leaves from as
-- component.connection_ports.network.source. The same list was called
-- component.dependent_ports. Each saved rule, and each binding with criteria
-- of its own, is rewritten in place. Its version and its dates stay, so no
-- streak starts over and no alarm closes: the rule says what it said. The
-- audit trail keeps the words each change was made in.
CREATE FUNCTION pg_temp.og_ports_renamed(criteria jsonb) RETURNS jsonb
LANGUAGE sql IMMUTABLE AS $f$
  SELECT CASE WHEN criteria->>'expr' LIKE '%dependent\_ports%' THEN jsonb_set(criteria, '{expr}', to_jsonb(
    regexp_replace(criteria->>'expr',
      '\mcomponent\s*(\??\.\s*dependent_ports\M|(\?\.)?\s*\[\s*("dependent_ports"|''dependent_ports'')\s*\])',
      'component.connection_ports.network.source', 'g')))
  ELSE criteria END
$f$;

UPDATE public.component_event_rule
SET fire_criteria = pg_temp.og_ports_renamed(fire_criteria), clear_criteria = pg_temp.og_ports_renamed(clear_criteria)
WHERE fire_criteria->>'expr' LIKE '%dependent\_ports%' OR clear_criteria->>'expr' LIKE '%dependent\_ports%';

UPDATE public.component_event_rule_binding
SET fire_criteria = pg_temp.og_ports_renamed(fire_criteria), clear_criteria = pg_temp.og_ports_renamed(clear_criteria)
WHERE fire_criteria->>'expr' LIKE '%dependent\_ports%' OR clear_criteria->>'expr' LIKE '%dependent\_ports%';

DROP FUNCTION pg_temp.og_ports_renamed(jsonb);

-- migrate:down

UPDATE public.component_event_rule
SET fire_criteria = replace(fire_criteria::text, 'component.connection_ports.network.source', 'component.dependent_ports')::jsonb,
  clear_criteria = replace(clear_criteria::text, 'component.connection_ports.network.source', 'component.dependent_ports')::jsonb
WHERE fire_criteria::text LIKE '%connection\_ports%' OR clear_criteria::text LIKE '%connection\_ports%';

UPDATE public.component_event_rule_binding
SET fire_criteria = replace(fire_criteria::text, 'component.connection_ports.network.source', 'component.dependent_ports')::jsonb,
  clear_criteria = replace(clear_criteria::text, 'component.connection_ports.network.source', 'component.dependent_ports')::jsonb
WHERE fire_criteria::text LIKE '%connection\_ports%' OR clear_criteria::text LIKE '%connection\_ports%';
