-- migrate:up
-- #3224, #3252, #3254: a component event rule applies where it is bound, not
-- where a selector reaches. A binding gains a third point, the transport (an
-- official probe rule binds to the transport its endpoints are probed over),
-- and an official flag (a binding the boot seed ships, overridden but never
-- deleted). Every selector becomes bindings, then the selector retires:
--   - a component list becomes a binding on each listed component;
--   - a component type becomes a binding on each product whose type is that
--     type or one beneath it;
--   - an empty selector (every component) becomes a binding on each product
--     reporting the rule's key (its contract, its driver's emits, or a sample
--     its components already hold), or, for an official rule on a probe key,
--     on each transport whose probe lands it; an operator's rule on a key
--     every endpoint's probe lands binds to every product, on a key only
--     some transports' probes land to each product with an endpoint on such
--     a transport, and on a key no product reports yet to every product.
-- Rules, firings, streaks and alarms are untouched.

ALTER TABLE public.component_event_rule_binding ADD COLUMN IF NOT EXISTS transport text;
ALTER TABLE public.component_event_rule_binding ADD COLUMN IF NOT EXISTS official boolean NOT NULL DEFAULT false;
ALTER TABLE public.component_event_rule_binding DROP CONSTRAINT IF EXISTS component_event_rule_binding_point_check;
ALTER TABLE public.component_event_rule_binding ADD CONSTRAINT component_event_rule_binding_point_check
    CHECK (num_nonnulls(product_id, component_id, transport) = 1);
CREATE UNIQUE INDEX IF NOT EXISTS component_event_rule_binding_transport_key
    ON public.component_event_rule_binding (rule_id, transport) WHERE transport IS NOT NULL;

DO $$
DECLARE held text;
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = 'public' AND table_name = 'component_event_rule' AND column_name = 'selector') THEN
    -- A component list: each listed component that still exists.
    INSERT INTO public.component_event_rule_binding (rule_id, component_id)
    SELECT r.id, c.id
      FROM public.component_event_rule r
      CROSS JOIN LATERAL jsonb_array_elements_text(coalesce(r.selector->'components', '[]'::jsonb)) x(ref)
      JOIN public.component c ON c.id::text = x.ref
    ON CONFLICT (rule_id, component_id) WHERE component_id IS NOT NULL DO NOTHING;

    -- A component type: every product of that type or one beneath it.
    INSERT INTO public.component_event_rule_binding (rule_id, product_id)
    WITH RECURSIVE named(rule_id, type_id) AS (
        SELECT r.id, t.id
          FROM public.component_event_rule r
          CROSS JOIN LATERAL jsonb_array_elements_text(coalesce(r.selector->'component_types', '[]'::jsonb)) x(name)
          JOIN public.component_type_in_effect() t ON t.name = x.name
    ), down(rule_id, type_id) AS (
        SELECT rule_id, type_id FROM named
        UNION
        SELECT down.rule_id, ct.id FROM public.component_type ct JOIN down ON ct.parent_id = down.type_id
    )
    SELECT DISTINCT down.rule_id, p.id FROM down JOIN public.product p ON p.component_type_id = down.type_id
    ON CONFLICT (rule_id, product_id) WHERE product_id IS NOT NULL DO NOTHING;

    -- An official rule on a probe key that watched every component: each
    -- transport whose probe lands the key, dialed or not (a udp endpoint's
    -- probe reports reachability too): the registry's pairs as this
    -- migration ships.
    INSERT INTO public.component_event_rule_binding (rule_id, transport, official)
    SELECT r.id, pk.transport, true
      FROM public.component_event_rule r
      JOIN (VALUES
        ('icmp', 'icmp-reachable'), ('icmp', 'icmp-rtt-avg'), ('icmp', 'endpoint-reachable'), ('tcp', 'tcp-open'),
        ('tcp', 'tcp-connect-time'), ('tcp', 'endpoint-reachable'), ('tls', 'tcp-open'), ('tls', 'tcp-connect-time'),
        ('tls', 'tls-handshake-time'), ('tls', 'endpoint-responsive'), ('tls', 'tls-certificate-expiry'),
        ('tls', 'tls-certificate-days-left'), ('tls', 'endpoint-reachable'), ('udp', 'endpoint-responsive'),
        ('udp', 'endpoint-responsive-reason'), ('udp', 'udp-response-time'), ('udp', 'endpoint-reachable'),
        ('telnet', 'tcp-open'), ('telnet', 'tcp-connect-time'), ('telnet', 'telnet-response-time'),
        ('telnet', 'endpoint-responsive'), ('telnet', 'endpoint-reachable'), ('ssh', 'tcp-open'),
        ('ssh', 'tcp-connect-time'), ('ssh', 'ssh-handshake-time'), ('ssh', 'endpoint-responsive'),
        ('ssh', 'endpoint-authenticated'), ('ssh', 'endpoint-reachable'), ('http', 'tcp-open'),
        ('http', 'tcp-connect-time'), ('http', 'http-response-time'), ('http', 'endpoint-responsive'),
        ('http', 'endpoint-reachable'), ('https', 'tcp-open'), ('https', 'tcp-connect-time'),
        ('https', 'tls-handshake-time'), ('https', 'http-response-time'), ('https', 'endpoint-responsive'),
        ('https', 'tls-certificate-expiry'), ('https', 'tls-certificate-days-left'), ('https', 'endpoint-reachable'),
        ('websocket', 'tcp-open'), ('websocket', 'tcp-connect-time'), ('websocket', 'http-response-time'),
        ('websocket', 'endpoint-responsive'), ('websocket', 'endpoint-reachable'), ('wss', 'tcp-open'),
        ('wss', 'tcp-connect-time'), ('wss', 'tls-handshake-time'), ('wss', 'http-response-time'),
        ('wss', 'endpoint-responsive'), ('wss', 'tls-certificate-expiry'), ('wss', 'tls-certificate-days-left'),
        ('wss', 'endpoint-reachable'), ('snmp', 'endpoint-responsive'), ('snmp', 'endpoint-responsive-reason'),
        ('snmp', 'snmp-response-time'), ('snmp', 'endpoint-authenticated'), ('snmp', 'endpoint-reachable')
      ) pk(transport, key) ON pk.key = r.sample_key
     WHERE r.official
       AND coalesce(jsonb_array_length(r.selector->'components'), 0) = 0
       AND coalesce(jsonb_array_length(r.selector->'component_types'), 0) = 0
    ON CONFLICT (rule_id, transport) WHERE transport IS NOT NULL DO NOTHING;

    -- Any other rule that watched every component: each product reporting
    -- its key, every product for an operator's rule on a key every probe
    -- lands, or each product with an endpoint on a transport whose probe
    -- lands it for a key only some probes land (#3257). A
    -- sample a component already holds counts as reporting; the metric
    -- series are read only where the narrow metric lane stands.
    held := '';
    IF to_regclass('public.metric_series') IS NOT NULL THEN
      held := $h$ OR EXISTS (SELECT 1 FROM public.metric_series s JOIN public.metric_type t ON t.id = s.metric_type_id
                             WHERE s.owner_kind = 'component' AND s.owner_id = c.id AND t.name = r.sample_key)$h$;
    END IF;
    EXECUTE $q$
    INSERT INTO public.component_event_rule_binding (rule_id, product_id, official)
    SELECT r.id, p.id, r.official
      FROM public.component_event_rule r
      JOIN public.product p ON (
            (NOT r.official AND r.sample_key = ANY (ARRAY['collection-failed', 'endpoint-reachable', 'endpoint-rejection', 'endpoint-rejection-reason', 'hold-expiry-count', 'poll-cpu-time', 'poll-due-count', 'poll-duration', 'poll-failure-count', 'poll-held-count', 'poll-skipped-count', 'push-message-count', 'push-unclaimed-count', 'session-reason', 'session-state', 'ssh-host-key', 'tls-certificate']))
         OR (NOT r.official AND EXISTS (SELECT 1 FROM (VALUES
              ('icmp', 'icmp-reachable'), ('icmp', 'icmp-rtt-avg'), ('tcp', 'tcp-open'),
              ('tcp', 'tcp-connect-time'), ('tls', 'tcp-open'), ('tls', 'tcp-connect-time'),
              ('tls', 'tls-handshake-time'), ('tls', 'endpoint-responsive'),
              ('tls', 'tls-certificate-expiry'), ('tls', 'tls-certificate-days-left'),
              ('udp', 'endpoint-responsive'), ('udp', 'endpoint-responsive-reason'),
              ('udp', 'udp-response-time'), ('telnet', 'tcp-open'), ('telnet', 'tcp-connect-time'),
              ('telnet', 'telnet-response-time'), ('telnet', 'endpoint-responsive'), ('ssh', 'tcp-open'),
              ('ssh', 'tcp-connect-time'), ('ssh', 'ssh-handshake-time'), ('ssh', 'endpoint-responsive'),
              ('ssh', 'endpoint-authenticated'), ('http', 'tcp-open'), ('http', 'tcp-connect-time'),
              ('http', 'http-response-time'), ('http', 'endpoint-responsive'), ('https', 'tcp-open'),
              ('https', 'tcp-connect-time'), ('https', 'tls-handshake-time'),
              ('https', 'http-response-time'), ('https', 'endpoint-responsive'),
              ('https', 'tls-certificate-expiry'), ('https', 'tls-certificate-days-left'),
              ('websocket', 'tcp-open'), ('websocket', 'tcp-connect-time'),
              ('websocket', 'http-response-time'), ('websocket', 'endpoint-responsive'), ('wss', 'tcp-open'),
              ('wss', 'tcp-connect-time'), ('wss', 'tls-handshake-time'), ('wss', 'http-response-time'),
              ('wss', 'endpoint-responsive'), ('wss', 'tls-certificate-expiry'),
              ('wss', 'tls-certificate-days-left'), ('snmp', 'endpoint-responsive'),
              ('snmp', 'endpoint-responsive-reason'), ('snmp', 'snmp-response-time'),
              ('snmp', 'endpoint-authenticated')
             ) pk(transport, key) JOIN public.endpoint e ON e.transport = pk.transport JOIN public.component c ON c.id = e.component
             WHERE pk.key = r.sample_key AND c.product_id = p.id))
         OR EXISTS (SELECT 1 FROM public.product_property pp JOIN public.property_type t ON t.id = pp.property_type_id
                     WHERE pp.product_id = p.id AND t.name = r.sample_key)
         OR EXISTS (SELECT 1 FROM public.product_metric pm JOIN public.metric_type t ON t.id = pm.metric_type_id
                     WHERE pm.product_id = p.id AND t.name = r.sample_key)
         OR EXISTS (SELECT 1 FROM public.driver d
                      CROSS JOIN LATERAL jsonb_array_elements(coalesce(d.spec->'polls', '[]'::jsonb) || coalesce(d.spec->'listeners', '[]'::jsonb)) f
                      CROSS JOIN LATERAL jsonb_array_elements(coalesce(f->'emits', '[]'::jsonb)) e
                     WHERE d.id = p.driver_id
                       AND (e->>'name' = r.sample_key OR left(e->>'name', length(r.sample_key) + 1) = r.sample_key || '['))
         OR EXISTS (SELECT 1 FROM public.component c
                     WHERE c.product_id = p.id
                       AND (EXISTS (SELECT 1 FROM public.property s JOIN public.property_type t ON t.id = s.property_type_id
                                     WHERE s.component_id = c.id AND t.name = r.sample_key)$q$ || held || $q$)))
     WHERE coalesce(jsonb_array_length(r.selector->'components'), 0) = 0
       AND coalesce(jsonb_array_length(r.selector->'component_types'), 0) = 0
       AND NOT EXISTS (SELECT 1 FROM public.component_event_rule_binding b WHERE b.rule_id = r.id AND b.transport IS NOT NULL)
    ON CONFLICT (rule_id, product_id) WHERE product_id IS NOT NULL DO NOTHING$q$;

    -- An operator's rule that watched every component and that no product
    -- reports yet (a key a push or a calc rule writes) keeps watching every
    -- component: it binds to every product.
    INSERT INTO public.component_event_rule_binding (rule_id, product_id)
    SELECT r.id, p.id
      FROM public.component_event_rule r CROSS JOIN public.product p
     WHERE NOT r.official
       AND coalesce(jsonb_array_length(r.selector->'components'), 0) = 0
       AND coalesce(jsonb_array_length(r.selector->'component_types'), 0) = 0
       AND NOT EXISTS (SELECT 1 FROM public.component_event_rule_binding b WHERE b.rule_id = r.id)
    ON CONFLICT (rule_id, product_id) WHERE product_id IS NOT NULL DO NOTHING;

    ALTER TABLE public.component_event_rule DROP COLUMN selector;
  END IF;
END $$;

-- migrate:down
-- The selector returns, rebuilt from the bindings as nearly as it can say
-- them: a rule bound to components lists them, and any other rule watches
-- every component again. Product and transport bindings have no selector
-- spelling; transport bindings go, since a two-point binding cannot hold
-- them.
ALTER TABLE public.component_event_rule ADD COLUMN IF NOT EXISTS selector jsonb NOT NULL DEFAULT '{}'::jsonb;
UPDATE public.component_event_rule r
   SET selector = jsonb_build_object('components', b.ids)
  FROM (SELECT rule_id, jsonb_agg(component_id::text ORDER BY component_id) AS ids
          FROM public.component_event_rule_binding WHERE component_id IS NOT NULL GROUP BY rule_id) b
 WHERE b.rule_id = r.id;
DELETE FROM public.component_event_rule_binding WHERE transport IS NOT NULL;
DROP INDEX IF EXISTS public.component_event_rule_binding_transport_key;
ALTER TABLE public.component_event_rule_binding DROP CONSTRAINT IF EXISTS component_event_rule_binding_point_check;
ALTER TABLE public.component_event_rule_binding ADD CONSTRAINT component_event_rule_binding_point_check
    CHECK (num_nonnulls(product_id, component_id) = 1);
ALTER TABLE public.component_event_rule_binding DROP COLUMN IF EXISTS official;
ALTER TABLE public.component_event_rule_binding DROP COLUMN IF EXISTS transport;
