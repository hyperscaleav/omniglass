-- migrate:up
-- #2905, finishing #2891 (ADR-2877 point 10): the PDU's per-outlet types
-- outlet-1-state .. outlet-4-state became one key, outlet-state, the outlet
-- its instance. The #2891 backfill (20261129154749) carried their series and
-- the event rules reading them, but not a calc rule's input, which had no
-- instance to hold; such an input kept its retired type alive and read
-- nothing new. An input now names an instance (20261202200000), and this
-- one-time data backfill carries them over.
--
-- What moves: every calc rule input reading a shipped (og) outlet-N-state
-- (held by its type's id, so no operator type of that name can shadow it) is
-- rewritten in place to read outlet-state at instance N, its alias and
-- position kept, so the rule's reduce binds what it bound: before #2891 the
-- input read outlet N's one value at the empty instance, and now it reads
-- the same series at instance N. An input whose rule already reads
-- outlet-state at N stays (a rule reads a key once per instance); none can
-- yet, since no input named an instance before this.
--
-- Each rule so carried bumps its version and is audited as the platform with
-- the reason "outlet-N-state became outlet-state at instance N (#2905)", its
-- inputs before and after. Derived state is rebuilt, as a rule write rebuilds
-- it: its state rows and marks go, and an enabled rule is marked on each
-- owner it held state or a mark on, and each that may now hold one of its
-- property inputs (a component holding a value of one, a system one of whose
-- assigned members does), so the tick computes it at the new version without
-- waiting for an outlet to change. A mark on an
-- owner the rule does not select is dropped by the serve, which rechecks the
-- selector. Calculated values already written are history and stay.
--
-- Last, each retired type nothing references any more is deleted, as the
-- #2891 backfill deletes it, under the same explicit guard (property and
-- unbound_identity reference the type ON DELETE CASCADE) and keeping one that
-- anything else still names (a calc rule's output, an unbound identity).
--
-- Forward-only and idempotent: once it has run no calc input reads a shipped
-- outlet-N-state, so a re-run rewrites, audits and marks nothing, and a
-- database that never held the retired types gains nothing.

CREATE TEMPORARY TABLE og_outlet_calc_key ON COMMIT DROP AS
  SELECT t.id, t.name, substr(t.name, 8, 1) AS instance, s.id AS state_id
  FROM public.property_type t
  JOIN public.property_type s ON s.namespace = 'og' AND s.name = 'outlet-state'
  WHERE t.namespace = 'og' AND t.name IN ('outlet-1-state', 'outlet-2-state', 'outlet-3-state', 'outlet-4-state');

CREATE TEMPORARY TABLE og_outlet_calc_input ON COMMIT DROP AS
  SELECT i.rule_id, i.position, k.instance, k.state_id
  FROM public.calc_rule_input i JOIN og_outlet_calc_key k ON k.id = i.property_type_id
  WHERE NOT EXISTS (SELECT 1 FROM public.calc_rule_input o
    WHERE o.rule_id = i.rule_id AND o.property_type_id = k.state_id AND o.instance = k.instance);

-- og_outlet_calc_inputs is a rule's inputs as the audit records them: alias,
-- key by name and, when held, instance, in order.
CREATE OR REPLACE FUNCTION pg_temp.og_outlet_calc_inputs(rule uuid) RETURNS jsonb LANGUAGE sql STABLE AS $$
  SELECT coalesce(jsonb_agg(jsonb_build_object('alias', i.alias, 'key', coalesce(pt.name, mt.name))
      || CASE WHEN i.instance <> '' THEN jsonb_build_object('instance', i.instance) ELSE '{}'::jsonb END
    ORDER BY i.position), '[]'::jsonb)
  FROM public.calc_rule_input i
  LEFT JOIN public.property_type pt ON pt.id = i.property_type_id
  LEFT JOIN public.metric_type mt ON mt.id = i.metric_type_id
  WHERE i.rule_id = rule
$$;

CREATE TEMPORARY TABLE og_outlet_calc_rule ON COMMIT DROP AS
  SELECT r.id, r.version, r.enabled, r.owner_kind, pg_temp.og_outlet_calc_inputs(r.id) AS inputs
  FROM public.calc_rule r WHERE r.id IN (SELECT rule_id FROM og_outlet_calc_input);

-- 1. The inputs, in place.
UPDATE public.calc_rule_input i SET property_type_id = m.state_id, instance = m.instance
FROM og_outlet_calc_input m
WHERE i.rule_id = m.rule_id AND i.position = m.position;

-- 2. The rules: a new version, audited.
UPDATE public.calc_rule r SET version = r.version + 1, updated_at = now()
WHERE r.id IN (SELECT id FROM og_outlet_calc_rule);

INSERT INTO public.audit_log (verb, resource, resource_id, old, new)
SELECT 'update', 'calc_rule', o.id::text,
  jsonb_build_object('version', o.version, 'inputs', o.inputs),
  jsonb_build_object('version', o.version + 1, 'inputs', pg_temp.og_outlet_calc_inputs(o.id),
    'reason', 'outlet-N-state became outlet-state at instance N (#2905)')
FROM og_outlet_calc_rule o;

-- 3. Derived state rebuilt: the rules' state and marks go, and an enabled
-- rule is marked where it may compute, in (rule, owner) order.
CREATE TEMPORARY TABLE og_outlet_calc_owner ON COMMIT DROP AS
  SELECT s.rule_id, s.owner_kind, s.component_id, s.system_id FROM public.calc_rule_state s
  WHERE s.rule_id IN (SELECT id FROM og_outlet_calc_rule)
  UNION
  SELECT p.rule_id, p.owner_kind, p.component_id, p.system_id FROM public.calc_pending p
  WHERE p.rule_id IN (SELECT id FROM og_outlet_calc_rule)
  UNION
  SELECT o.id, 'component', c.id, NULL::uuid
  FROM og_outlet_calc_rule o CROSS JOIN public.component c
  WHERE o.owner_kind = 'component' AND EXISTS (SELECT 1 FROM public.calc_rule_input i
    JOIN public.property x ON x.component_id = c.id AND x.property_type_id = i.property_type_id WHERE i.rule_id = o.id)
  UNION
  SELECT o.id, 'system', NULL::uuid, a.system_id
  FROM og_outlet_calc_rule o CROSS JOIN public.system_slot_assignment a
  WHERE o.owner_kind = 'system' AND EXISTS (SELECT 1 FROM public.calc_rule_input i
    JOIN public.property x ON x.component_id = a.component_id AND x.property_type_id = i.property_type_id WHERE i.rule_id = o.id);

DELETE FROM public.calc_rule_state s WHERE s.rule_id IN (SELECT id FROM og_outlet_calc_rule);
DELETE FROM public.calc_pending p WHERE p.rule_id IN (SELECT id FROM og_outlet_calc_rule);

INSERT INTO public.calc_pending (rule_id, owner_kind, component_id, system_id)
SELECT w.rule_id, w.owner_kind, w.component_id, w.system_id
FROM og_outlet_calc_owner w JOIN og_outlet_calc_rule o ON o.id = w.rule_id
WHERE o.enabled AND w.owner_kind = o.owner_kind
ORDER BY w.rule_id, w.component_id, w.system_id
ON CONFLICT ON CONSTRAINT calc_pending_key DO NOTHING;

-- 4. The retired types, each where nothing references it any more.
DO $$
DECLARE k record;
BEGIN
  FOR k IN SELECT id FROM og_outlet_calc_key LOOP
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
-- Forward-only: the rewrite keeps its record in the audit log, not in a form
-- a down could restore from.
