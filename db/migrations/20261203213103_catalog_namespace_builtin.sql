-- migrate:up
-- The platform's catalog namespace is builtin, not og (ADR-0318, amended):
-- it says what it is beside local, where og was opaque. Every og row moves to
-- builtin in place, keeping its uuid, so every sample, rule input, contract
-- line and audit row that names it by uuid keeps its meaning. The rule that
-- only the boot seed writes the platform's namespace moves with it (a builtin
-- row is official), and the search path and the local-name guard read
-- builtin. Idempotent: a re-run finds no og row and rewrites the same bodies.

-- An operator who already used builtin as a namespace holds rows the rename
-- cannot take over: refuse, naming them, rather than merge or relabel them.
DO $$
DECLARE
  t text;
  clash text;
BEGIN
  FOREACH t IN ARRAY ARRAY[
    'metric_type', 'property_type', 'event_type', 'command_type',
    'component_type', 'system_type', 'location_type', 'secret_type',
    'severity_level', 'notification_type', 'event_rule', 'action_rule', 'calc_rule',
    'vendor', 'product', 'driver', 'standard', 'role', 'notification_target']
  LOOP
    EXECUTE format($q$SELECT string_agg(b.name, ', ' ORDER BY b.name) FROM %1$I b
      WHERE b.namespace = 'builtin'
        AND (NOT b.official OR EXISTS (SELECT 1 FROM %1$I o WHERE o.namespace = 'og' AND o.name = b.name))$q$, t)
      INTO clash;
    IF clash IS NOT NULL THEN
      RAISE EXCEPTION 'the platform namespace becomes builtin, but %.namespace builtin already holds an operator''s rows (%); rename them into another namespace and migrate again', t, clash;
    END IF;
  END LOOP;
END $$;

DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY[
    'metric_type', 'property_type', 'event_type', 'command_type',
    'component_type', 'system_type', 'location_type', 'secret_type',
    'severity_level', 'notification_type', 'event_rule', 'action_rule', 'calc_rule',
    'vendor', 'product', 'driver', 'standard', 'role', 'notification_target']
  LOOP
    EXECUTE format('ALTER TABLE %I DROP CONSTRAINT IF EXISTS %I', t, t || '_og_official_check');
    EXECUTE format('UPDATE %I SET namespace = %L WHERE namespace = %L', t, 'builtin', 'og');
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = t || '_builtin_official_check') THEN
      EXECUTE format('ALTER TABLE %I ADD CONSTRAINT %I CHECK (namespace <> %L OR official)',
        t, t || '_builtin_official_check', 'builtin');
    END IF;
  END LOOP;
END $$;

-- The search path: local, then the builtin rows local does not shadow.
DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY[
    'command_type', 'component_type', 'system_type', 'location_type', 'secret_type',
    'notification_type', 'event_rule', 'action_rule', 'calc_rule',
    'vendor', 'product', 'driver', 'standard', 'notification_target']
  LOOP
    EXECUTE format($f$
      CREATE OR REPLACE FUNCTION public.%1$I() RETURNS SETOF public.%2$I LANGUAGE sql STABLE AS $b$
        SELECT t.* FROM public.%2$I t
        WHERE t.namespace = 'local'
           OR (t.namespace = 'builtin' AND NOT EXISTS (
                SELECT 1 FROM public.%2$I l WHERE l.namespace = 'local' AND l.name = t.name))
      $b$ $f$, t || '_in_effect', t);
  END LOOP;
END $$;

-- The three signal catalogs share one name space (ADR-1307), and a reserved
-- key held in both tiers reaches no reader (#1447).
DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['metric_type', 'property_type', 'event_type']
  LOOP
    EXECUTE format($f$
      CREATE OR REPLACE FUNCTION public.%1$I() RETURNS SETOF public.%2$I LANGUAGE sql STABLE AS $b$
        SELECT t.* FROM public.%2$I t
        WHERE (t.namespace = 'local'
               AND NOT (EXISTS (SELECT 1 FROM public.reserved_key r WHERE r.name = lower(t.name))
                        AND (EXISTS (SELECT 1 FROM public.metric_type o WHERE o.namespace = 'builtin' AND o.name = t.name)
                             OR EXISTS (SELECT 1 FROM public.property_type o WHERE o.namespace = 'builtin' AND o.name = t.name)
                             OR EXISTS (SELECT 1 FROM public.event_type o WHERE o.namespace = 'builtin' AND o.name = t.name))))
           OR (t.namespace = 'builtin'
               AND NOT EXISTS (SELECT 1 FROM public.metric_type l WHERE l.namespace = 'local' AND l.name = t.name)
               AND NOT EXISTS (SELECT 1 FROM public.property_type l WHERE l.namespace = 'local' AND l.name = t.name)
               AND NOT EXISTS (SELECT 1 FROM public.event_type l WHERE l.namespace = 'local' AND l.name = t.name))
      $b$ $f$, t || '_in_effect', t);
  END LOOP;
END $$;

-- Roles refuse ambiguity rather than shadow (#318).
CREATE OR REPLACE FUNCTION public.role_in_effect() RETURNS SETOF public.role LANGUAGE sql STABLE AS $b$
  SELECT t.* FROM public.role t
  WHERE t.namespace IN ('local', 'builtin')
    AND NOT EXISTS (SELECT 1 FROM public.role o
                    WHERE o.namespace IN ('local', 'builtin') AND o.name = t.name AND o.id <> t.id)
$b$;

-- An operator's own create or rename never takes a name builtin holds (#1432).
CREATE OR REPLACE FUNCTION public.catalog_local_name_free() RETURNS trigger LANGUAGE plpgsql AS $f$
DECLARE held boolean;
BEGIN
  IF NEW.namespace = 'local' AND (TG_OP = 'INSERT' OR NEW.name IS DISTINCT FROM OLD.name OR NEW.namespace IS DISTINCT FROM OLD.namespace) THEN
    -- EXECUTE does not set FOUND, so the answer is selected into a variable.
    EXECUTE format('SELECT EXISTS (SELECT 1 FROM %I WHERE namespace = %L AND name = $1 AND id <> $2)', TG_TABLE_NAME, 'builtin')
      INTO held USING NEW.name, NEW.id;
    IF held THEN
      RAISE EXCEPTION 'builtin/% already holds the name %', NEW.name, NEW.name
        USING ERRCODE = 'unique_violation', CONSTRAINT = TG_TABLE_NAME || '_namespace_name_key';
    END IF;
  END IF;
  RETURN NEW;
END $f$;

-- migrate:down
-- The mirror: builtin rows go back to og, with the og bodies and checks.
DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY[
    'metric_type', 'property_type', 'event_type', 'command_type',
    'component_type', 'system_type', 'location_type', 'secret_type',
    'severity_level', 'notification_type', 'event_rule', 'action_rule', 'calc_rule',
    'vendor', 'product', 'driver', 'standard', 'role', 'notification_target']
  LOOP
    EXECUTE format('ALTER TABLE %I DROP CONSTRAINT IF EXISTS %I', t, t || '_builtin_official_check');
    EXECUTE format('UPDATE %I SET namespace = %L WHERE namespace = %L', t, 'og', 'builtin');
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = t || '_og_official_check') THEN
      EXECUTE format('ALTER TABLE %I ADD CONSTRAINT %I CHECK (namespace <> %L OR official) NOT VALID',
        t, t || '_og_official_check', 'og');
    END IF;
  END LOOP;
END $$;

DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY[
    'command_type', 'component_type', 'system_type', 'location_type', 'secret_type',
    'notification_type', 'event_rule', 'action_rule', 'calc_rule',
    'vendor', 'product', 'driver', 'standard', 'notification_target']
  LOOP
    EXECUTE format($f$
      CREATE OR REPLACE FUNCTION public.%1$I() RETURNS SETOF public.%2$I LANGUAGE sql STABLE AS $b$
        SELECT t.* FROM public.%2$I t
        WHERE t.namespace = 'local'
           OR (t.namespace = 'og' AND NOT EXISTS (
                SELECT 1 FROM public.%2$I l WHERE l.namespace = 'local' AND l.name = t.name))
      $b$ $f$, t || '_in_effect', t);
  END LOOP;
END $$;

DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['metric_type', 'property_type', 'event_type']
  LOOP
    EXECUTE format($f$
      CREATE OR REPLACE FUNCTION public.%1$I() RETURNS SETOF public.%2$I LANGUAGE sql STABLE AS $b$
        SELECT t.* FROM public.%2$I t
        WHERE (t.namespace = 'local'
               AND NOT (EXISTS (SELECT 1 FROM public.reserved_key r WHERE r.name = lower(t.name))
                        AND (EXISTS (SELECT 1 FROM public.metric_type o WHERE o.namespace = 'og' AND o.name = t.name)
                             OR EXISTS (SELECT 1 FROM public.property_type o WHERE o.namespace = 'og' AND o.name = t.name)
                             OR EXISTS (SELECT 1 FROM public.event_type o WHERE o.namespace = 'og' AND o.name = t.name))))
           OR (t.namespace = 'og'
               AND NOT EXISTS (SELECT 1 FROM public.metric_type l WHERE l.namespace = 'local' AND l.name = t.name)
               AND NOT EXISTS (SELECT 1 FROM public.property_type l WHERE l.namespace = 'local' AND l.name = t.name)
               AND NOT EXISTS (SELECT 1 FROM public.event_type l WHERE l.namespace = 'local' AND l.name = t.name))
      $b$ $f$, t || '_in_effect', t);
  END LOOP;
END $$;

CREATE OR REPLACE FUNCTION public.role_in_effect() RETURNS SETOF public.role LANGUAGE sql STABLE AS $b$
  SELECT t.* FROM public.role t
  WHERE t.namespace IN ('local', 'og')
    AND NOT EXISTS (SELECT 1 FROM public.role o
                    WHERE o.namespace IN ('local', 'og') AND o.name = t.name AND o.id <> t.id)
$b$;

CREATE OR REPLACE FUNCTION public.catalog_local_name_free() RETURNS trigger LANGUAGE plpgsql AS $f$
DECLARE held boolean;
BEGIN
  IF NEW.namespace = 'local' AND (TG_OP = 'INSERT' OR NEW.name IS DISTINCT FROM OLD.name OR NEW.namespace IS DISTINCT FROM OLD.namespace) THEN
    -- EXECUTE does not set FOUND, so the answer is selected into a variable.
    EXECUTE format('SELECT EXISTS (SELECT 1 FROM %I WHERE namespace = %L AND name = $1 AND id <> $2)', TG_TABLE_NAME, 'og')
      INTO held USING NEW.name, NEW.id;
    IF held THEN
      RAISE EXCEPTION 'og/% already holds the name %', NEW.name, NEW.name
        USING ERRCODE = 'unique_violation', CONSTRAINT = TG_TABLE_NAME || '_namespace_name_key';
    END IF;
  END IF;
  RETURN NEW;
END $f$;
