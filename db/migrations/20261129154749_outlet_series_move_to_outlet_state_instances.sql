-- migrate:up
-- #2891 (ADR-2877 point 10, the architect's ruling of 2026-11-29 on #2877):
-- the Ferrite PDU's outlets are one table, so their state is one key,
-- outlet-state, with the outlet as its instance (outlet 3 is outlet-state[3]).
-- Before this, the boot seed shipped one type per outlet, outlet-1-state ..
-- outlet-4-state, each read at the empty instance (#2885). This one-time data
-- backfill carries their history onto the new key and retires them, with no
-- deprecation period.
--
-- What moves: every row of a shipped (og) outlet-N-state type, whatever its
-- provenance, is rewritten in place to outlet-state at instance N, its time
-- and value kept, so a series is continuous across the change and the
-- driver's next walk lands on it. A row at the empty instance keeps its
-- source. A row still at another instance is one ADR-0456 stamped with an
-- endpoint whose name is no transport's (#2885 moved only transport-named
-- ones): that endpoint is its observer, so it becomes the source where the
-- row named none, and a row naming its observer keeps it. outlet-state is
-- written here, as the boot seed ships it, where the retired types exist and
-- it does not yet (the seed runs after the migrations and is authoritative on
-- it from then on).
--
-- Rules: a rule reading a retired type (one no operator type of that name
-- shadows in any of the three catalogs, which share one name space, as
-- property_type_in_effect() reads them) reads outlet-state, its criteria held to instance N (instance ==
-- "N" && (criterion)), a short-form criterion lowered to its expression first
-- as rules.Lower lowers a property's eq and ne; one that does not lower is left
-- for the judge to refuse, which holds the rule, as it did before. Its version
-- bumps. Derived state is rebuilt, as #2885 rebuilt it: an alarm the rule holds
-- open closes now, audited as the platform with the reason "re-keyed by
-- ADR-2877" (the boot then recomputes the health it held,
-- storage.HealRekeyedHealth), its firings and pending streaks go, and the rule
-- raises afresh at instance N on the next sample. A closed alarm is history and
-- stays.
--
-- Last, each retired type that nothing references any more is deleted, so a
-- database the old seed wrote reads as a fresh one; one anything still names
-- (an operator's calc rule input, an unbound identity) is kept, never forced.
-- The guard is explicit: property and unbound_identity reference the type ON
-- DELETE CASCADE, so a delete would take their rows rather than fail. A calc
-- rule reading a retired type is not carried over (its input has no instance
-- to hold it to); it keeps the type alive and reads nothing new.
--
-- Forward-only and idempotent: once it has run no shipped outlet-N-state type
-- remains with a row or a rule reading it, so a re-run
-- moves, closes and rewrites nothing. A database that never held the retired
-- types (a fresh one) gains nothing, not even outlet-state.

CREATE TEMPORARY TABLE og_outlet_key ON COMMIT DROP AS
  SELECT t.id, t.name, substr(t.name, 8, 1) AS instance
  FROM public.property_type t
  WHERE t.namespace = 'og' AND t.name IN ('outlet-1-state', 'outlet-2-state', 'outlet-3-state', 'outlet-4-state');

INSERT INTO public.property_type (namespace, name, label, data_type, validation, description, official)
SELECT 'og', 'outlet-state', 'Outlet State', 'string', '{"enum": ["on", "off"]}'::jsonb,
  'Whether one outlet of a power conditioner is switched on or off, as the component reports it. One instance per outlet, named by its number as the component numbers it (outlet 3 is instance 3).',
  true
WHERE EXISTS (SELECT 1 FROM og_outlet_key)
ON CONFLICT (namespace, name) DO NOTHING;

-- 1. The rules reading a retired type, and what they hold on its key: done
-- first, while the rule still names the old key.
CREATE TEMPORARY TABLE og_outlet_rule ON COMMIT DROP AS
  SELECT r.id, k.instance FROM public.event_rule r JOIN og_outlet_key k ON k.name = r.sample_key
  WHERE NOT EXISTS (SELECT 1 FROM public.property_type l WHERE l.namespace = 'local' AND l.name = r.sample_key)
    AND NOT EXISTS (SELECT 1 FROM public.metric_type l WHERE l.namespace = 'local' AND l.name = r.sample_key)
    AND NOT EXISTS (SELECT 1 FROM public.event_type l WHERE l.namespace = 'local' AND l.name = r.sample_key);

WITH closed AS (
  UPDATE public.alarm a SET cleared_at = now(), updated_at = now()
  WHERE a.cleared_at IS NULL AND a.raised_by_rule_id IN (SELECT id FROM og_outlet_rule)
  RETURNING a.id, a.component_id, a.dedup_key, a.cleared_at, a.raised_by_rule_id
)
INSERT INTO public.audit_log (verb, resource, resource_id, old, new)
SELECT 'update', 'alarm', c.id::text, jsonb_build_object('cleared_at', NULL),
  jsonb_build_object('component', comp.name, 'dedup_key', c.dedup_key, 'cleared_at', c.cleared_at,
    'raised_by_rule_id', c.raised_by_rule_id, 'Message', 're-keyed by ADR-2877', 'reason', 're-keyed by ADR-2877')
FROM closed c JOIN public.component comp ON comp.id = c.component_id;

DELETE FROM public.event_rule_firing f WHERE f.rule_id IN (SELECT id FROM og_outlet_rule);
DELETE FROM public.event_rule_state s WHERE s.rule_id IN (SELECT id FROM og_outlet_rule);

-- og_outlet_expr is a criterion as an expression: its expr, else a property
-- short form (eq or ne against text) lowered as rules.Lower writes it, else
-- null (it does not lower, and is left as it is).
CREATE OR REPLACE FUNCTION pg_temp.og_outlet_expr(c jsonb) RETURNS text LANGUAGE sql IMMUTABLE AS $$
  SELECT CASE
    WHEN c ? 'expr' THEN c->>'expr'
    WHEN c->>'op' IN ('eq', 'ne') AND jsonb_typeof(c->'value') = 'string'
      THEN 'value ' || CASE c->>'op' WHEN 'eq' THEN '==' ELSE '!=' END || ' ' || to_json(c->>'value')::text
  END
$$;

UPDATE public.event_rule r SET
  sample_key = 'outlet-state',
  fire_criteria = CASE WHEN pg_temp.og_outlet_expr(r.fire_criteria) IS NULL THEN r.fire_criteria
    ELSE jsonb_build_object('expr', 'instance == "' || m.instance || '" && (' || pg_temp.og_outlet_expr(r.fire_criteria) || ')') END,
  clear_criteria = CASE WHEN r.clear_criteria IS NULL OR pg_temp.og_outlet_expr(r.clear_criteria) IS NULL THEN r.clear_criteria
    ELSE jsonb_build_object('expr', 'instance == "' || m.instance || '" && (' || pg_temp.og_outlet_expr(r.clear_criteria) || ')') END,
  version = r.version + 1
FROM og_outlet_rule m WHERE r.id = m.id;

-- 2. The property lane: every row of a retired type, in place.
UPDATE public.property p SET
  property_type_id = (SELECT t.id FROM public.property_type t WHERE t.namespace = 'og' AND t.name = 'outlet-state'),
  source = CASE WHEN p.instance <> '' AND p.source = '' THEN p.instance ELSE p.source END,
  instance = k.instance
FROM og_outlet_key k
WHERE p.property_type_id = k.id;

-- 3. The retired types, each where nothing references it any more.
DO $$
DECLARE k record;
BEGIN
  FOR k IN SELECT id FROM og_outlet_key LOOP
    BEGIN
      DELETE FROM public.property_type t WHERE t.id = k.id
        AND NOT EXISTS (SELECT 1 FROM public.property p WHERE p.property_type_id = t.id)
        AND NOT EXISTS (SELECT 1 FROM public.unbound_identity u WHERE u.property_type_id = t.id);
    EXCEPTION WHEN foreign_key_violation THEN
      NULL;
    END;
  END LOOP;
END $$;

-- migrate:down
-- Forward-only: the backfill keeps no record of which rows it moved, so there
-- is nothing to undo it from.
