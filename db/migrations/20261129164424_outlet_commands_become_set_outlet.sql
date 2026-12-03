-- migrate:up
-- #2891 (the architect's ruling of 2026-11-29): the PDU's two outlet commands,
-- outlet-off and outlet-on (#1653), are dropped outright for one set-outlet,
-- whose params name the outlet and the state it switches to, with no
-- deprecation period. This one-time data backfill carries every command an
-- install issued of either onto set-outlet and retires the two types.
--
-- set-outlet is written here, as the boot seed ships it, where the old types
-- exist and it does not yet (the seed runs after the migrations and is
-- authoritative on it from then on). A type an operator's own driver still
-- binds is kept whole, its commands untouched, since that driver still
-- carries them, and becomes the operator's own (below); every command of any other shipped (og) outlet-off or
-- outlet-on is rewritten in place to set-outlet, its params
-- gaining the state it switched to (off or on), its id, status, timeline,
-- instance and caused event kept, each rewrite audited as the platform. The
-- old commands opened no intended value (they were fire-and-forget), so there
-- is no series to move. Then each old type this carried is deleted (the
-- shipped ferrite-pdu-api the boot seed rebinds to set-outlet).
--
-- Forward-only and idempotent: once it has run no og outlet-off or
-- outlet-on remains but one an operator's driver binds, which a re-run keeps
-- again, so a re-run rewrites nothing, and a database that
-- never held them (a fresh one) gains nothing, not even set-outlet.

CREATE TEMPORARY TABLE og_outlet_command ON COMMIT DROP AS
  SELECT t.id, t.name, CASE t.name WHEN 'outlet-off' THEN 'off' ELSE 'on' END AS state
  FROM public.command_type t
  WHERE t.namespace = 'og' AND t.name IN ('outlet-off', 'outlet-on')
    AND NOT EXISTS (SELECT 1 FROM public.driver d WHERE NOT d.official
      AND jsonb_path_exists(d.spec, '$.commands[*] ? (@.command_type == $ct)', jsonb_build_object('ct', t.name)));

INSERT INTO public.command_type (namespace, name, label, description, params_schema, settle_window_seconds,
    target_property_type_id, official, disruptive, quiet_seconds, hold_seconds, power_outlet_param,
    instance_param, value_param, disruptive_when)
SELECT 'og', 'set-outlet', 'Set Outlet', 'Switch one outlet of a PDU on or off.',
  '{"type": "object", "required": ["outlet", "state"], "properties": {"outlet": {"type": "integer", "minimum": 1, "maximum": 4}, "state": {"type": "string", "enum": ["on", "off"]}}}'::jsonb,
  90, (SELECT p.id FROM public.property_type p WHERE p.namespace = 'og' AND p.name = 'outlet-state'),
  true, true, 15, 300, 'outlet', 'outlet', 'state', '{"param": "state", "in": ["off"]}'::jsonb
WHERE EXISTS (SELECT 1 FROM og_outlet_command)
ON CONFLICT (namespace, name) DO NOTHING;

WITH moved AS (
  UPDATE public.command c SET
    command_type_id = (SELECT t.id FROM public.command_type t WHERE t.namespace = 'og' AND t.name = 'set-outlet'),
    params = coalesce(c.params, '{}'::jsonb) || jsonb_build_object('state', o.state)
  FROM og_outlet_command o
  WHERE c.command_type_id = o.id
  RETURNING c.id, c.params, o.name
)
INSERT INTO public.audit_log (verb, resource, resource_id, old, new)
SELECT 'update', 'command', m.id::text,
  jsonb_build_object('command_type', m.name, 'params', m.params - 'state'),
  jsonb_build_object('command_type', 'set-outlet', 'params', m.params, 'reason', 'outlet-off and outlet-on became set-outlet (#2891)')
FROM moved m;

DELETE FROM public.command_type t
WHERE t.id IN (SELECT id FROM og_outlet_command)
  AND NOT EXISTS (SELECT 1 FROM public.command c WHERE c.command_type_id = t.id);

-- A type kept for an operator's driver is no longer shipped, so no seed
-- reconciles or retires it: it becomes the operator's own (the local
-- namespace, not official), to edit or delete once their driver moves to
-- set-outlet, unless they already have a local type of that name.
UPDATE public.command_type t SET namespace = 'local', official = false
WHERE t.namespace = 'og' AND t.name IN ('outlet-off', 'outlet-on')
  AND t.id NOT IN (SELECT id FROM og_outlet_command)
  AND NOT EXISTS (SELECT 1 FROM public.command_type l WHERE l.namespace = 'local' AND l.name = t.name);

-- migrate:down
-- Forward-only: the rewrite keeps its record in the audit log, not in a form
-- a down could restore from.
