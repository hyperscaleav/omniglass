-- migrate:up
-- #3224, #3256: calc rules take the model the event rules have. calc_rule
-- splits by the tier it evaluates: its component rows stay, renamed
-- component_calc_rule, and its system rows move, ids and all, to
-- system_calc_rule. Each tier's satellites follow their rule table (inputs,
-- pending marks, state, kept fold hours), every row kept: a calculated
-- sample names its producer by id (source_rule_id, no foreign key), so an
-- output written before the split still names its rule after it. A rule
-- applies where it is bound: a component rule to a product (every component
-- built from it) or a component, a system rule to a standard (every system
-- built to it) or a system, each binding able to override the rule's enabled
-- and reduce there. Every selector becomes bindings, then the selector and
-- the owner kind (the table says it now) retire:
--   - a component list becomes a binding on each listed component, a system
--     list one on each listed system;
--   - a component type becomes a binding on each product of that type or one
--     beneath it; a system type a binding on each system of it (a standard
--     has no type to bind by);
--   - an empty selector becomes a binding on each point the rule fits, by
--     the fit a bind checks (fitCalcRule): a component rule on each product
--     reporting every one of its inputs (its contract declares it, its
--     driver emits it, a component calc rule derives it, it is a probe key,
--     or a platform product's key); a system rule on each standard, and each
--     system built to none, with slots for members to fill (any, for a rule
--     reading only its own series). A rule that fits nowhere keeps the
--     owners it already computed on, by evidence: it binds on the products
--     (a system rule, the systems) whose owners hold its output, and with no
--     output anywhere it stays unbound, so it computes nothing until an
--     operator binds it.
-- calc_fold_dirty is a series' invalidation, keyed by owner and key with no
-- rule, so it is no rule's satellite and stays as it is.

DO $$
DECLARE pair text[];
BEGIN
  FOREACH pair SLICE 1 IN ARRAY ARRAY[
    ['calc_rule', 'component_calc_rule'],
    ['calc_rule_input', 'component_calc_rule_input'],
    ['calc_pending', 'component_calc_rule_pending'],
    ['calc_rule_state', 'component_calc_rule_state'],
    ['calc_fold_hour', 'component_calc_rule_fold_hour']]
  LOOP
    IF to_regclass('public.' || pair[1]) IS NOT NULL AND to_regclass('public.' || pair[2]) IS NULL THEN
      EXECUTE format('ALTER TABLE public.%I RENAME TO %I', pair[1], pair[2]);
    END IF;
  END LOOP;
END $$;

-- Constraints, then indexes not backing one, spelled with the old names.
DO $$
DECLARE r record;
BEGIN
  FOR r IN SELECT con.conname, cls.relname FROM pg_constraint con
             JOIN pg_class cls ON cls.oid = con.conrelid
             JOIN pg_namespace n ON n.oid = cls.relnamespace
            WHERE n.nspname = 'public' AND con.conname ~ '^calc_(rule|pending|fold_hour)'
  LOOP
    EXECUTE format('ALTER TABLE public.%I RENAME CONSTRAINT %I TO %I', r.relname, r.conname,
      CASE WHEN r.conname ~ '^calc_rule' THEN 'component_' || r.conname
           WHEN r.conname ~ '^calc_pending' THEN 'component_calc_rule_pending' || substr(r.conname, length('calc_pending') + 1)
           ELSE 'component_calc_rule_fold_hour' || substr(r.conname, length('calc_fold_hour') + 1) END);
  END LOOP;
  FOR r IN SELECT cls.relname FROM pg_class cls JOIN pg_namespace n ON n.oid = cls.relnamespace
            WHERE n.nspname = 'public' AND cls.relkind = 'i' AND cls.relname ~ '^calc_(rule|pending|fold_hour)'
  LOOP
    EXECUTE format('ALTER INDEX public.%I RENAME TO %I', r.relname,
      CASE WHEN r.relname ~ '^calc_rule' THEN 'component_' || r.relname
           WHEN r.relname ~ '^calc_pending' THEN 'component_calc_rule_pending' || substr(r.relname, length('calc_pending') + 1)
           ELSE 'component_calc_rule_fold_hour' || substr(r.relname, length('calc_fold_hour') + 1) END);
  END LOOP;
END $$;

-- The catalog machinery (#1432): the in-effect function is named for, and
-- reads, its table, and the local-name trigger is named for it.
DROP FUNCTION IF EXISTS public.calc_rule_in_effect();
CREATE OR REPLACE FUNCTION public.component_calc_rule_in_effect() RETURNS SETOF public.component_calc_rule LANGUAGE sql STABLE AS $b$
  SELECT t.* FROM public.component_calc_rule t
  WHERE t.namespace = 'local'
     OR (t.namespace = 'builtin' AND NOT EXISTS (
          SELECT 1 FROM public.component_calc_rule l WHERE l.namespace = 'local' AND l.name = t.name))
$b$;
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'calc_rule_local_name_free') THEN
    ALTER TRIGGER calc_rule_local_name_free ON public.component_calc_rule RENAME TO component_calc_rule_local_name_free;
  END IF;
END $$;

-- The system tier: the same shapes, its own tables.
CREATE TABLE IF NOT EXISTS public.system_calc_rule (
    id uuid DEFAULT uuidv7() NOT NULL,
    name text NOT NULL,
    label text,
    description text DEFAULT ''::text NOT NULL,
    reduce jsonb NOT NULL,
    output_lane text NOT NULL,
    output_property_type_id uuid CONSTRAINT system_calc_rule_output_property_type_id_fkey REFERENCES public.property_type(id),
    output_metric_type_id uuid CONSTRAINT system_calc_rule_output_metric_type_id_fkey REFERENCES public.metric_type(id),
    enabled boolean DEFAULT true NOT NULL,
    official boolean DEFAULT false NOT NULL,
    version integer DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    namespace text DEFAULT 'local'::text NOT NULL,
    CONSTRAINT system_calc_rule_pkey PRIMARY KEY (id),
    CONSTRAINT system_calc_rule_namespace_name_key UNIQUE (namespace, name),
    CONSTRAINT system_calc_rule_builtin_official_check CHECK (((namespace <> 'builtin'::text) OR official)),
    CONSTRAINT system_calc_rule_namespace_check CHECK ((namespace ~ '^[a-z0-9][a-z0-9-]*$'::text)),
    CONSTRAINT system_calc_rule_output_check CHECK ((((output_lane = 'property'::text) AND (output_property_type_id IS NOT NULL) AND (output_metric_type_id IS NULL)) OR ((output_lane = 'metric'::text) AND (output_metric_type_id IS NOT NULL) AND (output_property_type_id IS NULL)))),
    CONSTRAINT system_calc_rule_output_lane_check CHECK ((output_lane = ANY (ARRAY['property'::text, 'metric'::text]))),
    CONSTRAINT system_calc_rule_reduce_check CHECK (((jsonb_typeof(reduce) = 'object'::text) AND (jsonb_typeof((reduce -> 'expr'::text)) = 'string'::text) AND (NOT (reduce ? 'reducer'::text))))
);
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'system_calc_rule_local_name_free') THEN
    CREATE TRIGGER system_calc_rule_local_name_free BEFORE INSERT OR UPDATE OF name, namespace ON public.system_calc_rule
      FOR EACH ROW EXECUTE FUNCTION public.catalog_local_name_free();
  END IF;
END $$;
CREATE OR REPLACE FUNCTION public.system_calc_rule_in_effect() RETURNS SETOF public.system_calc_rule LANGUAGE sql STABLE AS $b$
  SELECT t.* FROM public.system_calc_rule t
  WHERE t.namespace = 'local'
     OR (t.namespace = 'builtin' AND NOT EXISTS (
          SELECT 1 FROM public.system_calc_rule l WHERE l.namespace = 'local' AND l.name = t.name))
$b$;

CREATE TABLE IF NOT EXISTS public.system_calc_rule_input (
    rule_id uuid NOT NULL CONSTRAINT system_calc_rule_input_rule_id_fkey REFERENCES public.system_calc_rule(id) ON DELETE CASCADE,
    "position" integer NOT NULL,
    alias text NOT NULL,
    lane text NOT NULL,
    property_type_id uuid CONSTRAINT system_calc_rule_input_property_type_id_fkey REFERENCES public.property_type(id),
    metric_type_id uuid CONSTRAINT system_calc_rule_input_metric_type_id_fkey REFERENCES public.metric_type(id),
    window_seconds integer,
    instance text DEFAULT ''::text NOT NULL,
    "window" text,
    window_zone text,
    fold text,
    CONSTRAINT system_calc_rule_input_pkey PRIMARY KEY (rule_id, "position"),
    CONSTRAINT system_calc_rule_input_alias_key UNIQUE (rule_id, alias),
    CONSTRAINT system_calc_rule_input_fold_check CHECK (((("window" IS NULL) = (fold IS NULL)) AND (("window" IS NULL) OR (window_seconds IS NULL)) AND ((window_zone IS NULL) OR ("window" IS NOT NULL)))),
    CONSTRAINT system_calc_rule_input_key_check CHECK ((((lane = 'property'::text) AND (property_type_id IS NOT NULL) AND (metric_type_id IS NULL)) OR ((lane = 'metric'::text) AND (metric_type_id IS NOT NULL) AND (property_type_id IS NULL)))),
    CONSTRAINT system_calc_rule_input_lane_check CHECK ((lane = ANY (ARRAY['property'::text, 'metric'::text]))),
    CONSTRAINT system_calc_rule_input_position_check CHECK (("position" >= 0)),
    CONSTRAINT system_calc_rule_input_window_seconds_check CHECK (((window_seconds IS NULL) OR ((window_seconds >= 1) AND (window_seconds <= 3600))))
);
CREATE UNIQUE INDEX IF NOT EXISTS system_calc_rule_input_metric_key ON public.system_calc_rule_input
    (metric_type_id, rule_id, instance, COALESCE(fold, ''::text), COALESCE("window", ''::text), COALESCE(window_zone, ''::text)) WHERE (metric_type_id IS NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS system_calc_rule_input_property_key ON public.system_calc_rule_input
    (property_type_id, rule_id, instance, COALESCE(fold, ''::text), COALESCE("window", ''::text), COALESCE(window_zone, ''::text)) WHERE (property_type_id IS NOT NULL);

CREATE TABLE IF NOT EXISTS public.system_calc_rule_pending (
    rule_id uuid NOT NULL CONSTRAINT system_calc_rule_pending_rule_id_fkey REFERENCES public.system_calc_rule(id) ON DELETE CASCADE,
    component_id uuid CONSTRAINT system_calc_rule_pending_component_id_fkey REFERENCES public.component(id) ON DELETE CASCADE,
    system_id uuid CONSTRAINT system_calc_rule_pending_system_id_fkey REFERENCES public.system(id) ON DELETE CASCADE,
    marked_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT system_calc_rule_pending_key UNIQUE NULLS NOT DISTINCT (rule_id, component_id, system_id),
    CONSTRAINT system_calc_rule_pending_owner_check CHECK (((system_id IS NOT NULL) AND (component_id IS NULL)))
);
CREATE INDEX IF NOT EXISTS system_calc_rule_pending_marked_idx ON public.system_calc_rule_pending (marked_at);

CREATE TABLE IF NOT EXISTS public.system_calc_rule_state (
    rule_id uuid NOT NULL CONSTRAINT system_calc_rule_state_rule_id_fkey REFERENCES public.system_calc_rule(id) ON DELETE CASCADE,
    component_id uuid CONSTRAINT system_calc_rule_state_component_id_fkey REFERENCES public.component(id) ON DELETE CASCADE,
    system_id uuid CONSTRAINT system_calc_rule_state_system_id_fkey REFERENCES public.system(id) ON DELETE CASCADE,
    computed_at timestamp with time zone NOT NULL,
    rule_version integer NOT NULL,
    value jsonb,
    missing jsonb DEFAULT '[]'::jsonb NOT NULL,
    error text DEFAULT ''::text NOT NULL,
    stale jsonb DEFAULT '[]'::jsonb NOT NULL,
    skipped jsonb DEFAULT '[]'::jsonb NOT NULL,
    no_members_since timestamp with time zone,
    window_due_at timestamp with time zone,
    window_start timestamp with time zone,
    window_end timestamp with time zone,
    covered_from timestamp with time zone,
    covered_through timestamp with time zone,
    CONSTRAINT system_calc_rule_state_key UNIQUE NULLS NOT DISTINCT (rule_id, component_id, system_id),
    CONSTRAINT system_calc_rule_state_owner_check CHECK (((system_id IS NOT NULL) AND (component_id IS NULL)))
);
CREATE INDEX IF NOT EXISTS system_calc_rule_state_window_due_idx ON public.system_calc_rule_state (window_due_at) WHERE (window_due_at IS NOT NULL);

CREATE TABLE IF NOT EXISTS public.system_calc_rule_fold_hour (
    rule_id uuid NOT NULL,
    "position" integer NOT NULL,
    component_id uuid CONSTRAINT system_calc_rule_fold_hour_component_id_fkey REFERENCES public.component(id) ON DELETE CASCADE,
    system_id uuid CONSTRAINT system_calc_rule_fold_hour_system_id_fkey REFERENCES public.system(id) ON DELETE CASCADE,
    owner_id uuid GENERATED ALWAYS AS (COALESCE(component_id, system_id)) STORED NOT NULL,
    hour timestamp with time zone NOT NULL,
    rows_read bigint NOT NULL,
    n bigint,
    sm double precision,
    mn double precision,
    mx double precision,
    fv double precision,
    first_at timestamp with time zone,
    lv double precision,
    last_at timestamp with time zone,
    covered_from timestamp with time zone,
    series_gen bigint DEFAULT 0 NOT NULL,
    span_hours smallint DEFAULT 1 NOT NULL,
    gens bigint[] DEFAULT '{}'::bigint[] NOT NULL,
    CONSTRAINT system_calc_rule_fold_hour_pkey PRIMARY KEY (rule_id, "position", owner_id, hour),
    CONSTRAINT system_calc_rule_fold_hour_input_fkey FOREIGN KEY (rule_id, "position")
        REFERENCES public.system_calc_rule_input(rule_id, "position") ON DELETE CASCADE,
    CONSTRAINT system_calc_rule_fold_hour_owner_arc_check CHECK (((system_id IS NOT NULL) AND (component_id IS NULL))),
    CONSTRAINT system_calc_rule_fold_hour_span_check CHECK ((span_hours = ANY (ARRAY[1, 24])))
);
CREATE INDEX IF NOT EXISTS system_calc_rule_fold_hour_hour_brin ON public.system_calc_rule_fold_hour USING brin (hour);
CREATE INDEX IF NOT EXISTS system_calc_rule_fold_hour_owner_hour_idx ON public.system_calc_rule_fold_hour (owner_id, hour);
CREATE INDEX IF NOT EXISTS system_calc_rule_fold_hour_system_idx ON public.system_calc_rule_fold_hour (system_id);

-- Bindings: where a rule applies, and what it overrides there (NULL
-- inherits). rule_revision_id is revision-ready (#2977): NULL follows the
-- rule's current version.
CREATE TABLE IF NOT EXISTS public.component_calc_rule_binding (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    rule_id uuid NOT NULL REFERENCES public.component_calc_rule(id) ON DELETE CASCADE,
    product_id uuid REFERENCES public.product(id) ON DELETE CASCADE,
    component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    rule_revision_id uuid,
    enabled boolean,
    reduce jsonb,
    official boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT component_calc_rule_binding_point_check CHECK (num_nonnulls(product_id, component_id) = 1),
    CONSTRAINT component_calc_rule_binding_reduce_check CHECK (reduce IS NULL OR (jsonb_typeof(reduce) = 'object'
        AND jsonb_typeof(reduce -> 'expr') = 'string'))
);
CREATE UNIQUE INDEX IF NOT EXISTS component_calc_rule_binding_product_key
    ON public.component_calc_rule_binding (rule_id, product_id) WHERE product_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS component_calc_rule_binding_component_key
    ON public.component_calc_rule_binding (rule_id, component_id) WHERE component_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS component_calc_rule_binding_product_idx
    ON public.component_calc_rule_binding (product_id) WHERE product_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS component_calc_rule_binding_component_idx
    ON public.component_calc_rule_binding (component_id) WHERE component_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS public.system_calc_rule_binding (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    rule_id uuid NOT NULL REFERENCES public.system_calc_rule(id) ON DELETE CASCADE,
    standard_id uuid REFERENCES public.standard(id) ON DELETE CASCADE,
    system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    rule_revision_id uuid,
    enabled boolean,
    reduce jsonb,
    official boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT system_calc_rule_binding_point_check CHECK (num_nonnulls(standard_id, system_id) = 1),
    CONSTRAINT system_calc_rule_binding_reduce_check CHECK (reduce IS NULL OR (jsonb_typeof(reduce) = 'object'
        AND jsonb_typeof(reduce -> 'expr') = 'string'))
);
CREATE UNIQUE INDEX IF NOT EXISTS system_calc_rule_binding_standard_key
    ON public.system_calc_rule_binding (rule_id, standard_id) WHERE standard_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS system_calc_rule_binding_system_key
    ON public.system_calc_rule_binding (rule_id, system_id) WHERE system_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS system_calc_rule_binding_standard_idx
    ON public.system_calc_rule_binding (standard_id) WHERE standard_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS system_calc_rule_binding_system_idx
    ON public.system_calc_rule_binding (system_id) WHERE system_id IS NOT NULL;

-- The variable read index (#3255), as the event rules keep theirs: the
-- variables a rule's own reduce reads (binding_id null) and a binding's
-- overriding reduce reads (binding_id set). No backfill: a reduce stored
-- before this migration could not read var.
CREATE TABLE IF NOT EXISTS public.component_calc_rule_variable_read (
    rule_id uuid NOT NULL REFERENCES public.component_calc_rule(id) ON DELETE CASCADE,
    binding_id uuid REFERENCES public.component_calc_rule_binding(id) ON DELETE CASCADE,
    variable_name text NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS component_calc_rule_variable_read_entry_key
    ON public.component_calc_rule_variable_read (rule_id, binding_id, variable_name) NULLS NOT DISTINCT;
CREATE INDEX IF NOT EXISTS component_calc_rule_variable_read_name_idx
    ON public.component_calc_rule_variable_read (variable_name);
CREATE INDEX IF NOT EXISTS component_calc_rule_variable_read_binding_idx
    ON public.component_calc_rule_variable_read (binding_id) WHERE binding_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS public.system_calc_rule_variable_read (
    rule_id uuid NOT NULL REFERENCES public.system_calc_rule(id) ON DELETE CASCADE,
    binding_id uuid REFERENCES public.system_calc_rule_binding(id) ON DELETE CASCADE,
    variable_name text NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS system_calc_rule_variable_read_entry_key
    ON public.system_calc_rule_variable_read (rule_id, binding_id, variable_name) NULLS NOT DISTINCT;
CREATE INDEX IF NOT EXISTS system_calc_rule_variable_read_name_idx
    ON public.system_calc_rule_variable_read (variable_name);
CREATE INDEX IF NOT EXISTS system_calc_rule_variable_read_binding_idx
    ON public.system_calc_rule_variable_read (binding_id) WHERE binding_id IS NOT NULL;

DO $$
DECLARE held text;
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = 'public' AND table_name = 'component_calc_rule' AND column_name = 'owner_kind') THEN
    -- The system rows move with their satellites, ids kept, then leave the
    -- component tier (its satellites' copies going with them by cascade).
    INSERT INTO public.system_calc_rule (id, name, label, description, reduce, output_lane, output_property_type_id,
        output_metric_type_id, enabled, official, version, created_at, updated_at, namespace)
    SELECT id, name, label, description, reduce, output_lane, output_property_type_id,
        output_metric_type_id, enabled, official, version, created_at, updated_at, namespace
      FROM public.component_calc_rule WHERE owner_kind = 'system'
    ON CONFLICT (id) DO NOTHING;
    INSERT INTO public.system_calc_rule_input SELECT i.* FROM public.component_calc_rule_input i
      JOIN public.system_calc_rule r ON r.id = i.rule_id ON CONFLICT DO NOTHING;
    INSERT INTO public.system_calc_rule_pending (rule_id, component_id, system_id, marked_at) SELECT x.rule_id, x.component_id, x.system_id, x.marked_at FROM public.component_calc_rule_pending x
      JOIN public.system_calc_rule r ON r.id = x.rule_id WHERE x.owner_kind = 'system' ON CONFLICT DO NOTHING;
    INSERT INTO public.system_calc_rule_state (rule_id, component_id, system_id, computed_at, rule_version, value, missing, error, stale, skipped, no_members_since, window_due_at,
        window_start, window_end, covered_from, covered_through)
    SELECT x.rule_id, x.component_id, x.system_id, x.computed_at, x.rule_version, x.value, x.missing, x.error, x.stale, x.skipped, x.no_members_since, x.window_due_at, x.window_start, x.window_end, x.covered_from, x.covered_through FROM public.component_calc_rule_state x
      JOIN public.system_calc_rule r ON r.id = x.rule_id WHERE x.owner_kind = 'system' ON CONFLICT DO NOTHING;
    INSERT INTO public.system_calc_rule_fold_hour (rule_id, "position", component_id, system_id, hour, rows_read, n, sm, mn, mx, fv,
        first_at, lv, last_at, covered_from, series_gen, span_hours, gens)
    SELECT x.rule_id, x."position", x.component_id, x.system_id, x.hour, x.rows_read, x.n, x.sm, x.mn, x.mx, x.fv,
        x.first_at, x.lv, x.last_at, x.covered_from, x.series_gen, x.span_hours, x.gens
      FROM public.component_calc_rule_fold_hour x JOIN public.system_calc_rule r ON r.id = x.rule_id
     WHERE x.system_id IS NOT NULL ON CONFLICT DO NOTHING;

    -- Selectors become bindings. A component list, a system list: each
    -- listed owner that still exists.
    INSERT INTO public.component_calc_rule_binding (rule_id, component_id)
    SELECT r.id, c.id FROM public.component_calc_rule r
      CROSS JOIN LATERAL jsonb_array_elements_text(coalesce(r.selector->'components', '[]'::jsonb)) x(ref)
      JOIN public.component c ON c.id::text = x.ref
     WHERE r.owner_kind = 'component'
    ON CONFLICT (rule_id, component_id) WHERE component_id IS NOT NULL DO NOTHING;
    INSERT INTO public.system_calc_rule_binding (rule_id, system_id)
    SELECT r.id, s.id FROM public.component_calc_rule r
      CROSS JOIN LATERAL jsonb_array_elements_text(coalesce(r.selector->'systems', '[]'::jsonb)) x(ref)
      JOIN public.system s ON s.id::text = x.ref
     WHERE r.owner_kind = 'system'
    ON CONFLICT (rule_id, system_id) WHERE system_id IS NOT NULL DO NOTHING;

    -- A component type: every product of it or a type beneath it.
    INSERT INTO public.component_calc_rule_binding (rule_id, product_id)
    WITH RECURSIVE named(rule_id, type_id) AS (
        SELECT r.id, t.id FROM public.component_calc_rule r
          CROSS JOIN LATERAL jsonb_array_elements_text(coalesce(r.selector->'component_types', '[]'::jsonb)) x(name)
          JOIN public.component_type_in_effect() t ON t.name = x.name
         WHERE r.owner_kind = 'component'
    ), down(rule_id, type_id) AS (
        SELECT rule_id, type_id FROM named
        UNION
        SELECT down.rule_id, ct.id FROM public.component_type ct JOIN down ON ct.parent_id = down.type_id
    )
    SELECT DISTINCT down.rule_id, p.id FROM down JOIN public.product p ON p.component_type_id = down.type_id
    ON CONFLICT (rule_id, product_id) WHERE product_id IS NOT NULL DO NOTHING;

    -- A system type: every system of it or a type beneath it, bound itself.
    INSERT INTO public.system_calc_rule_binding (rule_id, system_id)
    WITH RECURSIVE named(rule_id, type_id) AS (
        SELECT r.id, t.id FROM public.component_calc_rule r
          CROSS JOIN LATERAL jsonb_array_elements_text(coalesce(r.selector->'system_types', '[]'::jsonb)) x(name)
          JOIN public.system_type t ON t.name = x.name
         WHERE r.owner_kind = 'system'
    ), down(rule_id, type_id) AS (
        SELECT rule_id, type_id FROM named
        UNION
        SELECT down.rule_id, st.id FROM public.system_type st JOIN down ON st.parent_id = down.type_id
    )
    SELECT DISTINCT down.rule_id, s.id FROM down JOIN public.system s ON s.system_type_id = down.type_id
    ON CONFLICT (rule_id, system_id) WHERE system_id IS NOT NULL DO NOTHING;

    -- An empty selector: each point the rule fits, by the fit a bind checks
    -- (fitCalcRule, pointReports and fitsProduct, spelled out here as this
    -- migration ships). A component rule fits a product reporting every one
    -- of its inputs. The probe keys and the platform products' keys are the
    -- registries' lists (probekeys.Native, writerclass) as they stand: a key
    -- every probe lands fits any product, a key only some transports' probes
    -- land (calc_fit_probe, the transport registry's pairs) a product with an
    -- endpoint on such a transport (#3257).
    CREATE TEMP TABLE calc_fit_probe (transport text, key text) ON COMMIT DROP;
    INSERT INTO calc_fit_probe (transport, key) VALUES
        ('icmp', 'icmp-reachable'), ('icmp', 'icmp-rtt-avg'), ('tcp', 'tcp-open'),
        ('tcp', 'tcp-connect-time'), ('tls', 'tcp-open'), ('tls', 'tcp-connect-time'),
        ('tls', 'tls-handshake-time'), ('tls', 'endpoint-responsive'), ('tls', 'tls-certificate-expiry'),
        ('tls', 'tls-certificate-days-left'), ('udp', 'endpoint-responsive'),
        ('udp', 'endpoint-responsive-reason'), ('udp', 'udp-response-time'), ('telnet', 'tcp-open'),
        ('telnet', 'tcp-connect-time'), ('telnet', 'telnet-response-time'),
        ('telnet', 'endpoint-responsive'), ('ssh', 'tcp-open'), ('ssh', 'tcp-connect-time'),
        ('ssh', 'ssh-handshake-time'), ('ssh', 'endpoint-responsive'), ('ssh', 'endpoint-authenticated'),
        ('http', 'tcp-open'), ('http', 'tcp-connect-time'), ('http', 'http-response-time'),
        ('http', 'endpoint-responsive'), ('https', 'tcp-open'), ('https', 'tcp-connect-time'),
        ('https', 'tls-handshake-time'), ('https', 'http-response-time'), ('https', 'endpoint-responsive'),
        ('https', 'tls-certificate-expiry'), ('https', 'tls-certificate-days-left'),
        ('websocket', 'tcp-open'), ('websocket', 'tcp-connect-time'), ('websocket', 'http-response-time'),
        ('websocket', 'endpoint-responsive'), ('wss', 'tcp-open'), ('wss', 'tcp-connect-time'),
        ('wss', 'tls-handshake-time'), ('wss', 'http-response-time'), ('wss', 'endpoint-responsive'),
        ('wss', 'tls-certificate-expiry'), ('wss', 'tls-certificate-days-left'),
        ('snmp', 'endpoint-responsive'), ('snmp', 'endpoint-responsive-reason'),
        ('snmp', 'snmp-response-time'), ('snmp', 'endpoint-authenticated');
    CREATE TEMP TABLE calc_fit_key (scope text, key text) ON COMMIT DROP;
    INSERT INTO calc_fit_key (scope, key)
    SELECT 'probe', k FROM unnest(ARRAY['collection-failed', 'endpoint-reachable', 'endpoint-rejection', 'endpoint-rejection-reason', 'hold-expiry-count', 'poll-cpu-time', 'poll-due-count', 'poll-duration', 'poll-failure-count', 'poll-held-count', 'poll-skipped-count', 'push-message-count', 'push-unclaimed-count', 'session-reason', 'session-state', 'ssh-host-key', 'tls-certificate']) k
    UNION ALL
    SELECT 'omniglass-server', k FROM unnest(ARRAY[
            'bus-consumer-ack-floor', 'bus-consumer-ack-pending', 'bus-consumer-pending', 'bus-consumer-redelivered', 'bus-request-count', 'bus-request-failure-count',
            'bus-stream-last-seq', 'bus-telemetry-ack-failure-count', 'bus-worklist-pull-count', 'bus-worklist-reply-bytes-max', 'calc-fold-count', 'calc-fold-duration',
            'calc-fold-rows', 'calc-pass-duration', 'calc-pending-depth', 'calc-served-count', 'data-dir-disk-used-ratio', 'db-connection-count',
            'db-connection-idle-in-transaction-count', 'db-connection-limit', 'db-pool-acquire-count', 'db-pool-acquired', 'db-pool-idle', 'db-pool-max',
            'db-pool-total', 'db-pool-wait-count', 'db-pool-wait-duration', 'db-size', 'db-slow-query-count', 'db-transaction-oldest-age',
            'delivery-in-count', 'delivery-loss-ratio', 'delivery-out-count', 'http-request-count', 'http-request-duration', 'http-request-duration-max',
            'ingest-batch-count', 'ingest-lag', 'ingest-lag-max', 'ingest-lane-busy', 'ingest-sample-count', 'metric-block-mark-lag',
            'metric-oldest-day-age', 'metric-partition-count', 'metric-partition-created-count', 'metric-partition-dropped-count', 'metric-trend-mark-lag', 'outbox-due-age',
            'outbox-queued-depth', 'process-cpu-seconds', 'process-fd-count', 'process-gc-pause', 'process-goroutine-count', 'process-heap-size',
            'process-uptime', 'push-lane-publish-count', 'push-lane-refusal-count', 'push-lane-turn-wait-max', 'push-lane-turn-wait-p99', 'retention-behind',
            'retention-deleted-count', 'retention-pass-duration', 'retention-pass-failure-count', 'retention-window-days', 'rule-sweep-age', 'server-started-at',
            'server-version', 'sweep-count', 'sweep-duration', 'sweep-failure-count', 'table-bytes']) k
    UNION ALL
    SELECT 'omniglass-outpost', k FROM unnest(ARRAY[
            'checkin-age', 'command-dispatch-latency', 'command-execution-latency', 'command-expired-count', 'command-pending-age', 'command-pending-count',
            'command-pull-failure-count', 'command-redelivery-count', 'command-stuck-count', 'delivery-in-count', 'delivery-loss-ratio', 'delivery-out-count',
            'lane-worker-count', 'process-cpu-seconds', 'process-fd-count', 'process-gc-pause', 'process-goroutine-count', 'process-heap-size',
            'process-uptime', 'schedule-gap-excess', 'schedule-lateness', 'schedule-skip-count', 'session-held-count', 'spool-batch-count',
            'tick-duration', 'tick-overrun-count', 'worker-busy-fraction', 'worklist-pull-loss-ratio', 'worklist-task-count']) k;

    -- Each point binds where the rule fits it, or where its owners already
    -- hold the rule's output (what it computed there before: a key reaching
    -- a product through a push or an endpoint's driver that no contract
    -- declares), one insert per point, so no owner it computed on stops at
    -- the upgrade: the shape the event rule backfill keeps (a product whose
    -- components hold its key). A rule that neither fits nor computed
    -- anywhere stays unbound. The metric series are read only where the
    -- narrow metric lane stands.
    held := '';
    IF to_regclass('public.metric_series') IS NOT NULL THEN
      held := $h$ OR EXISTS (SELECT 1 FROM public.metric_series s
                             WHERE s.owner_kind = 'component' AND s.owner_id = c.id AND s.metric_type_id = r.output_metric_type_id)$h$;
    END IF;
    EXECUTE $q$
    INSERT INTO public.component_calc_rule_binding (rule_id, product_id)
    SELECT r.id, p.id
      FROM public.component_calc_rule r CROSS JOIN public.product p
     WHERE r.owner_kind = 'component'
       AND coalesce(jsonb_array_length(r.selector->'components'), 0) = 0
       AND coalesce(jsonb_array_length(r.selector->'component_types'), 0) = 0
       AND (NOT EXISTS (
           SELECT 1 FROM public.component_calc_rule_input i
             LEFT JOIN public.property_type ipt ON ipt.id = i.property_type_id
             LEFT JOIN public.metric_type imt ON imt.id = i.metric_type_id
            WHERE i.rule_id = r.id AND NOT (
                  EXISTS (SELECT 1 FROM calc_fit_key f WHERE f.scope = 'probe' AND f.key = coalesce(ipt.name, imt.name))
               OR EXISTS (SELECT 1 FROM calc_fit_probe fp JOIN public.endpoint e ON e.transport = fp.transport
                            JOIN public.component pc ON pc.id = e.component
                           WHERE fp.key = coalesce(ipt.name, imt.name) AND pc.product_id = p.id)
               OR (p.namespace = 'builtin' AND EXISTS (SELECT 1 FROM calc_fit_key f WHERE f.scope = p.name AND f.key = coalesce(ipt.name, imt.name)))
               OR EXISTS (SELECT 1 FROM public.product_property pp JOIN public.property_type t ON t.id = pp.property_type_id
                           WHERE pp.product_id = p.id AND t.name = coalesce(ipt.name, imt.name))
               OR EXISTS (SELECT 1 FROM public.product_metric pm JOIN public.metric_type t ON t.id = pm.metric_type_id
                           WHERE pm.product_id = p.id AND t.name = coalesce(ipt.name, imt.name))
               OR EXISTS (SELECT 1 FROM public.driver d
                            CROSS JOIN LATERAL jsonb_array_elements(coalesce(d.spec->'polls', '[]'::jsonb) || coalesce(d.spec->'listeners', '[]'::jsonb)) f
                            CROSS JOIN LATERAL jsonb_array_elements(coalesce(f->'emits', '[]'::jsonb)) e
                           WHERE d.id = p.driver_id AND (e->>'name' = coalesce(ipt.name, imt.name)
                             OR left(e->>'name', length(coalesce(ipt.name, imt.name)) + 1) = coalesce(ipt.name, imt.name) || '['))
               OR EXISTS (SELECT 1 FROM public.component_calc_rule o
                            LEFT JOIN public.property_type opt ON opt.id = o.output_property_type_id
                            LEFT JOIN public.metric_type omt ON omt.id = o.output_metric_type_id
                           WHERE o.owner_kind = 'component' AND coalesce(opt.name, omt.name) = coalesce(ipt.name, imt.name))))
         OR EXISTS (SELECT 1 FROM public.component c
                     WHERE c.product_id = p.id
                       AND (EXISTS (SELECT 1 FROM public.property s WHERE s.component_id = c.id AND s.property_type_id = r.output_property_type_id)$q$
                            || held || $q$)))
    ON CONFLICT (rule_id, product_id) WHERE product_id IS NOT NULL DO NOTHING$q$;

    -- A system rule fits a standard, or a system (on it or its standard),
    -- with slots for its members to fill; a rule reading only its own series
    -- (every input a fold) fits any. A standard binds where the rule fits it
    -- or a system built to it holds the rule's output; a system binds where
    -- no standard binding of the rule already reaches it and the rule fits it
    -- by its own slots or the system holds the output, so a system built to a
    -- slotless standard with slots of its own keeps computing.
    held := '';
    IF to_regclass('public.metric_series') IS NOT NULL THEN
      held := $h$ OR EXISTS (SELECT 1 FROM public.metric_series x
                             WHERE x.owner_kind = 'system' AND x.owner_id = s.id AND x.metric_type_id = r.output_metric_type_id)$h$;
    END IF;
    EXECUTE $q$
    INSERT INTO public.system_calc_rule_binding (rule_id, standard_id)
    SELECT r.id, st.id FROM public.component_calc_rule r CROSS JOIN public.standard st
     WHERE r.owner_kind = 'system'
       AND coalesce(jsonb_array_length(r.selector->'systems'), 0) = 0
       AND coalesce(jsonb_array_length(r.selector->'system_types'), 0) = 0
       AND (NOT EXISTS (SELECT 1 FROM public.component_calc_rule_input i WHERE i.rule_id = r.id AND i.fold IS NULL)
            OR EXISTS (SELECT 1 FROM public.system_slot sl WHERE sl.owner_kind = 'standard' AND sl.standard_id = st.id)
            OR EXISTS (SELECT 1 FROM public.system s
                        WHERE s.standard_id = st.id
                          AND (EXISTS (SELECT 1 FROM public.property x WHERE x.system_id = s.id AND x.property_type_id = r.output_property_type_id)$q$
                               || held || $q$)))
    ON CONFLICT (rule_id, standard_id) WHERE standard_id IS NOT NULL DO NOTHING$q$;
    EXECUTE $q$
    INSERT INTO public.system_calc_rule_binding (rule_id, system_id)
    SELECT r.id, s.id FROM public.component_calc_rule r CROSS JOIN public.system s
     WHERE r.owner_kind = 'system'
       AND coalesce(jsonb_array_length(r.selector->'systems'), 0) = 0
       AND coalesce(jsonb_array_length(r.selector->'system_types'), 0) = 0
       AND NOT EXISTS (SELECT 1 FROM public.system_calc_rule_binding b WHERE b.rule_id = r.id AND b.standard_id = s.standard_id)
       AND (NOT EXISTS (SELECT 1 FROM public.component_calc_rule_input i WHERE i.rule_id = r.id AND i.fold IS NULL)
            OR EXISTS (SELECT 1 FROM public.system_slot sl WHERE sl.owner_kind = 'system' AND sl.system_id = s.id)
            OR EXISTS (SELECT 1 FROM public.property x WHERE x.system_id = s.id AND x.property_type_id = r.output_property_type_id)$q$
            || held || $q$)
    ON CONFLICT (rule_id, system_id) WHERE system_id IS NOT NULL DO NOTHING$q$;

    DELETE FROM public.component_calc_rule WHERE owner_kind = 'system';
    ALTER TABLE public.component_calc_rule DROP COLUMN selector;
    ALTER TABLE public.component_calc_rule DROP COLUMN owner_kind;
  END IF;
END $$;

-- What stays in a component tier's satellites is a component's. The tier
-- says what its owner is, so its pending marks and states carry no owner
-- kind (#3329); the owner arc stays, as on the fold hours, so one statement
-- serves both tiers.
ALTER TABLE public.component_calc_rule_pending DROP CONSTRAINT IF EXISTS component_calc_rule_pending_owner_kind_check;
ALTER TABLE public.component_calc_rule_pending DROP CONSTRAINT IF EXISTS component_calc_rule_pending_owner_check;
ALTER TABLE public.component_calc_rule_pending DROP CONSTRAINT IF EXISTS component_calc_rule_pending_key;
ALTER TABLE public.component_calc_rule_pending DROP COLUMN IF EXISTS owner_kind;
ALTER TABLE public.component_calc_rule_pending ADD CONSTRAINT component_calc_rule_pending_key UNIQUE NULLS NOT DISTINCT (rule_id, component_id, system_id);
ALTER TABLE public.component_calc_rule_pending ADD CONSTRAINT component_calc_rule_pending_owner_check
    CHECK (((component_id IS NOT NULL) AND (system_id IS NULL)));
ALTER TABLE public.component_calc_rule_state DROP CONSTRAINT IF EXISTS component_calc_rule_state_owner_kind_check;
ALTER TABLE public.component_calc_rule_state DROP CONSTRAINT IF EXISTS component_calc_rule_state_owner_check;
ALTER TABLE public.component_calc_rule_state DROP CONSTRAINT IF EXISTS component_calc_rule_state_key;
ALTER TABLE public.component_calc_rule_state DROP COLUMN IF EXISTS owner_kind;
ALTER TABLE public.component_calc_rule_state ADD CONSTRAINT component_calc_rule_state_key UNIQUE NULLS NOT DISTINCT (rule_id, component_id, system_id);
ALTER TABLE public.component_calc_rule_state ADD CONSTRAINT component_calc_rule_state_owner_check
    CHECK (((component_id IS NOT NULL) AND (system_id IS NULL)));
ALTER TABLE public.component_calc_rule_fold_hour DROP CONSTRAINT IF EXISTS component_calc_rule_fold_hour_owner_arc_check;
ALTER TABLE public.component_calc_rule_fold_hour ADD CONSTRAINT component_calc_rule_fold_hour_owner_arc_check
    CHECK (((component_id IS NOT NULL) AND (system_id IS NULL)));
DROP INDEX IF EXISTS public.component_calc_rule_fold_hour_system_idx;

-- migrate:down
-- The selector and the owner kind return, the system rows move back with
-- their satellites (a name the component tier already holds taking a
-- -system suffix), and the selector is rebuilt from the bindings as nearly
-- as it can say them: a rule bound to owners alone lists them, any other
-- rule selects every owner of its kind again. Overrides have no spelling
-- there and go.
ALTER TABLE public.component_calc_rule_fold_hour DROP CONSTRAINT IF EXISTS component_calc_rule_fold_hour_owner_arc_check;
ALTER TABLE public.component_calc_rule_fold_hour ADD CONSTRAINT component_calc_rule_fold_hour_owner_arc_check
    CHECK ((num_nonnulls(component_id, system_id) = 1));
CREATE INDEX IF NOT EXISTS component_calc_rule_fold_hour_system_idx ON public.component_calc_rule_fold_hour (system_id) WHERE (system_id IS NOT NULL);
ALTER TABLE public.component_calc_rule_state ADD COLUMN IF NOT EXISTS owner_kind text NOT NULL DEFAULT 'component';
ALTER TABLE public.component_calc_rule_state ALTER COLUMN owner_kind DROP DEFAULT;
ALTER TABLE public.component_calc_rule_state DROP CONSTRAINT IF EXISTS component_calc_rule_state_key;
ALTER TABLE public.component_calc_rule_state ADD CONSTRAINT component_calc_rule_state_key UNIQUE NULLS NOT DISTINCT (rule_id, owner_kind, component_id, system_id);
ALTER TABLE public.component_calc_rule_pending ADD COLUMN IF NOT EXISTS owner_kind text NOT NULL DEFAULT 'component';
ALTER TABLE public.component_calc_rule_pending ALTER COLUMN owner_kind DROP DEFAULT;
ALTER TABLE public.component_calc_rule_pending DROP CONSTRAINT IF EXISTS component_calc_rule_pending_key;
ALTER TABLE public.component_calc_rule_pending ADD CONSTRAINT component_calc_rule_pending_key UNIQUE NULLS NOT DISTINCT (rule_id, owner_kind, component_id, system_id);
ALTER TABLE public.component_calc_rule_state DROP CONSTRAINT IF EXISTS component_calc_rule_state_owner_check;
ALTER TABLE public.component_calc_rule_state ADD CONSTRAINT component_calc_rule_state_owner_check
    CHECK ((((owner_kind = 'component'::text) AND (component_id IS NOT NULL) AND (system_id IS NULL)) OR ((owner_kind = 'system'::text) AND (system_id IS NOT NULL) AND (component_id IS NULL))));
ALTER TABLE public.component_calc_rule_state ADD CONSTRAINT component_calc_rule_state_owner_kind_check
    CHECK ((owner_kind = ANY (ARRAY['component'::text, 'system'::text])));
ALTER TABLE public.component_calc_rule_pending DROP CONSTRAINT IF EXISTS component_calc_rule_pending_owner_check;
ALTER TABLE public.component_calc_rule_pending ADD CONSTRAINT component_calc_rule_pending_owner_check
    CHECK ((((owner_kind = 'component'::text) AND (component_id IS NOT NULL) AND (system_id IS NULL)) OR ((owner_kind = 'system'::text) AND (system_id IS NOT NULL) AND (component_id IS NULL))));
ALTER TABLE public.component_calc_rule_pending ADD CONSTRAINT component_calc_rule_pending_owner_kind_check
    CHECK ((owner_kind = ANY (ARRAY['component'::text, 'system'::text])));

ALTER TABLE public.component_calc_rule ADD COLUMN IF NOT EXISTS owner_kind text NOT NULL DEFAULT 'component';
ALTER TABLE public.component_calc_rule ALTER COLUMN owner_kind DROP DEFAULT;
ALTER TABLE public.component_calc_rule ADD COLUMN IF NOT EXISTS selector jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE public.component_calc_rule DROP CONSTRAINT IF EXISTS component_calc_rule_owner_kind_check;
ALTER TABLE public.component_calc_rule ADD CONSTRAINT component_calc_rule_owner_kind_check
    CHECK ((owner_kind = ANY (ARRAY['component'::text, 'system'::text])));
UPDATE public.component_calc_rule r SET selector = jsonb_build_object('components', b.ids)
  FROM (SELECT rule_id, jsonb_agg(component_id::text ORDER BY component_id) AS ids
          FROM public.component_calc_rule_binding WHERE component_id IS NOT NULL GROUP BY rule_id) b
 WHERE b.rule_id = r.id
   AND NOT EXISTS (SELECT 1 FROM public.component_calc_rule_binding x WHERE x.rule_id = r.id AND x.product_id IS NOT NULL);
DO $$ BEGIN
  IF to_regclass('public.system_calc_rule') IS NOT NULL THEN
    INSERT INTO public.component_calc_rule (id, name, label, description, owner_kind, selector, reduce, output_lane, output_property_type_id,
        output_metric_type_id, enabled, official, version, created_at, updated_at, namespace)
    SELECT r.id,
        CASE WHEN EXISTS (SELECT 1 FROM public.component_calc_rule c WHERE c.name = r.name AND c.namespace = r.namespace)
             THEN r.name || '-system' ELSE r.name END,
        r.label, r.description, 'system',
        coalesce((SELECT jsonb_build_object('systems', jsonb_agg(b.system_id::text ORDER BY b.system_id))
                    FROM public.system_calc_rule_binding b WHERE b.rule_id = r.id AND b.system_id IS NOT NULL
                     AND NOT EXISTS (SELECT 1 FROM public.system_calc_rule_binding x WHERE x.rule_id = r.id AND x.standard_id IS NOT NULL)
                   HAVING count(*) > 0), '{}'::jsonb),
        r.reduce, r.output_lane, r.output_property_type_id, r.output_metric_type_id, r.enabled, r.official, r.version, r.created_at,
        r.updated_at, r.namespace
      FROM public.system_calc_rule r
    ON CONFLICT (id) DO NOTHING;
    INSERT INTO public.component_calc_rule_input SELECT i.* FROM public.system_calc_rule_input i ON CONFLICT DO NOTHING;
    INSERT INTO public.component_calc_rule_pending (owner_kind, rule_id, component_id, system_id, marked_at) SELECT 'system', x.rule_id, x.component_id, x.system_id, x.marked_at FROM public.system_calc_rule_pending x ON CONFLICT DO NOTHING;
    INSERT INTO public.component_calc_rule_state (owner_kind, rule_id, component_id, system_id, computed_at, rule_version, value, missing, error, stale, skipped, no_members_since, window_due_at,
        window_start, window_end, covered_from, covered_through)
    SELECT 'system', x.rule_id, x.component_id, x.system_id, x.computed_at, x.rule_version, x.value, x.missing, x.error, x.stale, x.skipped, x.no_members_since, x.window_due_at, x.window_start, x.window_end, x.covered_from, x.covered_through FROM public.system_calc_rule_state x ON CONFLICT DO NOTHING;
    INSERT INTO public.component_calc_rule_fold_hour (rule_id, "position", component_id, system_id, hour, rows_read, n, sm, mn, mx, fv,
        first_at, lv, last_at, covered_from, series_gen, span_hours, gens)
    SELECT rule_id, "position", component_id, system_id, hour, rows_read, n, sm, mn, mx, fv,
        first_at, lv, last_at, covered_from, series_gen, span_hours, gens FROM public.system_calc_rule_fold_hour ON CONFLICT DO NOTHING;
  END IF;
END $$;
DROP TABLE IF EXISTS public.system_calc_rule_variable_read;
DROP TABLE IF EXISTS public.component_calc_rule_variable_read;
DROP TABLE IF EXISTS public.system_calc_rule_binding;
DROP TABLE IF EXISTS public.component_calc_rule_binding;
DROP TABLE IF EXISTS public.system_calc_rule_fold_hour;
DROP TABLE IF EXISTS public.system_calc_rule_state;
DROP TABLE IF EXISTS public.system_calc_rule_pending;
DROP TABLE IF EXISTS public.system_calc_rule_input;
DROP FUNCTION IF EXISTS public.system_calc_rule_in_effect();
DROP TABLE IF EXISTS public.system_calc_rule;

DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'component_calc_rule_local_name_free') THEN
    ALTER TRIGGER component_calc_rule_local_name_free ON public.component_calc_rule RENAME TO calc_rule_local_name_free;
  END IF;
END $$;
DROP FUNCTION IF EXISTS public.component_calc_rule_in_effect();

DO $$
DECLARE r record;
BEGIN
  FOR r IN SELECT con.conname, cls.relname FROM pg_constraint con
             JOIN pg_class cls ON cls.oid = con.conrelid
             JOIN pg_namespace n ON n.oid = cls.relnamespace
            WHERE n.nspname = 'public' AND con.conname ~ '^component_calc_rule'
  LOOP
    EXECUTE format('ALTER TABLE public.%I RENAME CONSTRAINT %I TO %I', r.relname, r.conname,
      CASE WHEN r.conname ~ '^component_calc_rule_pending' THEN 'calc_pending' || substr(r.conname, length('component_calc_rule_pending') + 1)
           WHEN r.conname ~ '^component_calc_rule_fold_hour' THEN 'calc_fold_hour' || substr(r.conname, length('component_calc_rule_fold_hour') + 1)
           ELSE substr(r.conname, length('component_') + 1) END);
  END LOOP;
  FOR r IN SELECT cls.relname FROM pg_class cls JOIN pg_namespace n ON n.oid = cls.relnamespace
            WHERE n.nspname = 'public' AND cls.relkind = 'i' AND cls.relname ~ '^component_calc_rule'
  LOOP
    EXECUTE format('ALTER INDEX public.%I RENAME TO %I', r.relname,
      CASE WHEN r.relname ~ '^component_calc_rule_pending' THEN 'calc_pending' || substr(r.relname, length('component_calc_rule_pending') + 1)
           WHEN r.relname ~ '^component_calc_rule_fold_hour' THEN 'calc_fold_hour' || substr(r.relname, length('component_calc_rule_fold_hour') + 1)
           ELSE substr(r.relname, length('component_') + 1) END);
  END LOOP;
END $$;

DO $$
DECLARE pair text[];
BEGIN
  FOREACH pair SLICE 1 IN ARRAY ARRAY[
    ['component_calc_rule_fold_hour', 'calc_fold_hour'],
    ['component_calc_rule_state', 'calc_rule_state'],
    ['component_calc_rule_pending', 'calc_pending'],
    ['component_calc_rule_input', 'calc_rule_input'],
    ['component_calc_rule', 'calc_rule']]
  LOOP
    IF to_regclass('public.' || pair[1]) IS NOT NULL AND to_regclass('public.' || pair[2]) IS NULL THEN
      EXECUTE format('ALTER TABLE public.%I RENAME TO %I', pair[1], pair[2]);
    END IF;
  END LOOP;
END $$;
CREATE OR REPLACE FUNCTION public.calc_rule_in_effect() RETURNS SETOF public.calc_rule LANGUAGE sql STABLE AS $b$
  SELECT t.* FROM public.calc_rule t
  WHERE t.namespace = 'local'
     OR (t.namespace = 'builtin' AND NOT EXISTS (
          SELECT 1 FROM public.calc_rule l WHERE l.namespace = 'local' AND l.name = t.name))
$b$;
