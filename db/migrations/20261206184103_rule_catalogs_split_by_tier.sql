-- migrate:up
-- #3224, #3251: rule catalogs are named for the tier they evaluate. The
-- component event rule (event_rule) becomes component_event_rule and the
-- system event rule (#3248's standard_rule) becomes system_event_rule, each
-- with its satellites, constraints, indexes and catalog machinery, and each
-- gains a binding table a rule is bound through. Renames keep every row and
-- every foreign key; nothing is copied or dropped.

DO $$
DECLARE pair text[];
BEGIN
  FOREACH pair SLICE 1 IN ARRAY ARRAY[
    ['event_rule', 'component_event_rule'],
    ['event_rule_state', 'component_event_rule_state'],
    ['event_rule_live', 'component_event_rule_live'],
    ['event_rule_firing', 'component_event_rule_firing'],
    ['standard_rule', 'system_event_rule'],
    ['standard_rule_read', 'system_event_rule_read'],
    ['standard_rule_state', 'system_event_rule_state'],
    ['standard_rule_due', 'system_event_rule_due']]
  LOOP
    IF to_regclass('public.' || pair[1]) IS NOT NULL AND to_regclass('public.' || pair[2]) IS NULL THEN
      EXECUTE format('ALTER TABLE public.%I RENAME TO %I', pair[1], pair[2]);
    END IF;
  END LOOP;
END $$;

DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = 'public' AND table_name = 'alarm' AND column_name = 'standard_rule_id')
     AND NOT EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = 'public' AND table_name = 'alarm' AND column_name = 'system_event_rule_id') THEN
    ALTER TABLE public.alarm RENAME COLUMN standard_rule_id TO system_event_rule_id;
  END IF;
END $$;

-- Constraints, then indexes not backing one, spelled with the old names.
DO $$
DECLARE r record;
BEGIN
  FOR r IN SELECT con.conname, cls.relname FROM pg_constraint con
             JOIN pg_class cls ON cls.oid = con.conrelid
             JOIN pg_namespace n ON n.oid = cls.relnamespace
            WHERE n.nspname = 'public' AND (con.conname ~ '^event_rule' OR con.conname ~ 'standard_rule')
  LOOP
    EXECUTE format('ALTER TABLE public.%I RENAME CONSTRAINT %I TO %I', r.relname, r.conname,
      CASE WHEN r.conname ~ '^event_rule' THEN 'component_' || r.conname
           ELSE replace(r.conname, 'standard_rule', 'system_event_rule') END);
  END LOOP;
  FOR r IN SELECT cls.relname FROM pg_class cls JOIN pg_namespace n ON n.oid = cls.relnamespace
            WHERE n.nspname = 'public' AND cls.relkind = 'i'
              AND (cls.relname ~ '^event_rule' OR cls.relname ~ 'standard_rule')
  LOOP
    EXECUTE format('ALTER INDEX public.%I RENAME TO %I', r.relname,
      CASE WHEN r.relname ~ '^event_rule' THEN 'component_' || r.relname
           ELSE replace(r.relname, 'standard_rule', 'system_event_rule') END);
  END LOOP;
END $$;

-- The catalog machinery (the search path, #1432): the in-effect function is
-- named for, and reads, its table, and the local-name trigger is named for it.
DROP FUNCTION IF EXISTS public.event_rule_in_effect();
CREATE OR REPLACE FUNCTION public.component_event_rule_in_effect() RETURNS SETOF public.component_event_rule LANGUAGE sql STABLE AS $b$
  SELECT t.* FROM public.component_event_rule t
  WHERE t.namespace = 'local'
     OR (t.namespace = 'builtin' AND NOT EXISTS (
          SELECT 1 FROM public.component_event_rule l WHERE l.namespace = 'local' AND l.name = t.name))
$b$;
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'event_rule_local_name_free') THEN
    ALTER TRIGGER event_rule_local_name_free ON public.component_event_rule RENAME TO component_event_rule_local_name_free;
  END IF;
END $$;

-- A component event rule is bound to a product or a component; a system
-- event rule to a standard or a system. A binding names exactly one point,
-- once. rule_revision_id is revision-ready (#2977): NULL follows the rule's
-- current version. Every override column is NULL to inherit the rule's value,
-- typed as the rule's own column.
CREATE TABLE IF NOT EXISTS public.component_event_rule_binding (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    rule_id uuid NOT NULL REFERENCES public.component_event_rule(id) ON DELETE CASCADE,
    product_id uuid REFERENCES public.product(id) ON DELETE CASCADE,
    component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    rule_revision_id uuid,
    enabled boolean,
    severity text REFERENCES public.severity_level(name) ON UPDATE CASCADE,
    fire_criteria jsonb,
    clear_criteria jsonb,
    fire_sustain interval,
    clear_sustain interval,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT component_event_rule_binding_point_check CHECK (num_nonnulls(product_id, component_id) = 1)
);
CREATE UNIQUE INDEX IF NOT EXISTS component_event_rule_binding_product_key
    ON public.component_event_rule_binding (rule_id, product_id) WHERE product_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS component_event_rule_binding_component_key
    ON public.component_event_rule_binding (rule_id, component_id) WHERE component_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS component_event_rule_binding_product_idx
    ON public.component_event_rule_binding (product_id) WHERE product_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS component_event_rule_binding_component_idx
    ON public.component_event_rule_binding (component_id) WHERE component_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS public.system_event_rule_binding (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    rule_id uuid NOT NULL REFERENCES public.system_event_rule(id) ON DELETE CASCADE,
    standard_id uuid REFERENCES public.standard(id) ON DELETE CASCADE,
    system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    rule_revision_id uuid,
    enabled boolean,
    severity text REFERENCES public.severity_level(name) ON UPDATE CASCADE,
    fire_criteria text,
    clear_criteria text,
    fire_sustain_seconds integer CHECK (fire_sustain_seconds >= 0),
    clear_sustain_seconds integer CHECK (clear_sustain_seconds >= 0),
    official boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT system_event_rule_binding_point_check CHECK (num_nonnulls(standard_id, system_id) = 1)
);
CREATE UNIQUE INDEX IF NOT EXISTS system_event_rule_binding_standard_key
    ON public.system_event_rule_binding (rule_id, standard_id) WHERE standard_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS system_event_rule_binding_system_key
    ON public.system_event_rule_binding (rule_id, system_id) WHERE system_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS system_event_rule_binding_standard_idx
    ON public.system_event_rule_binding (standard_id) WHERE standard_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS system_event_rule_binding_system_idx
    ON public.system_event_rule_binding (system_id) WHERE system_id IS NOT NULL;

-- migrate:down
DROP TABLE IF EXISTS public.system_event_rule_binding;
DROP TABLE IF EXISTS public.component_event_rule_binding;

DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'component_event_rule_local_name_free') THEN
    ALTER TRIGGER component_event_rule_local_name_free ON public.component_event_rule RENAME TO event_rule_local_name_free;
  END IF;
END $$;
DROP FUNCTION IF EXISTS public.component_event_rule_in_effect();

DO $$
DECLARE r record;
BEGIN
  FOR r IN SELECT con.conname, cls.relname FROM pg_constraint con
             JOIN pg_class cls ON cls.oid = con.conrelid
             JOIN pg_namespace n ON n.oid = cls.relnamespace
            WHERE n.nspname = 'public' AND (con.conname ~ '^component_event_rule' OR con.conname ~ 'system_event_rule')
  LOOP
    EXECUTE format('ALTER TABLE public.%I RENAME CONSTRAINT %I TO %I', r.relname, r.conname,
      CASE WHEN r.conname ~ '^component_event_rule' THEN substr(r.conname, length('component_') + 1)
           ELSE replace(r.conname, 'system_event_rule', 'standard_rule') END);
  END LOOP;
  FOR r IN SELECT cls.relname FROM pg_class cls JOIN pg_namespace n ON n.oid = cls.relnamespace
            WHERE n.nspname = 'public' AND cls.relkind = 'i'
              AND (cls.relname ~ '^component_event_rule' OR cls.relname ~ 'system_event_rule')
  LOOP
    EXECUTE format('ALTER INDEX public.%I RENAME TO %I', r.relname,
      CASE WHEN r.relname ~ '^component_event_rule' THEN substr(r.relname, length('component_') + 1)
           ELSE replace(r.relname, 'system_event_rule', 'standard_rule') END);
  END LOOP;
END $$;

DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = 'public' AND table_name = 'alarm' AND column_name = 'system_event_rule_id') THEN
    ALTER TABLE public.alarm RENAME COLUMN system_event_rule_id TO standard_rule_id;
  END IF;
END $$;

DO $$
DECLARE pair text[];
BEGIN
  FOREACH pair SLICE 1 IN ARRAY ARRAY[
    ['component_event_rule', 'event_rule'],
    ['component_event_rule_state', 'event_rule_state'],
    ['component_event_rule_live', 'event_rule_live'],
    ['component_event_rule_firing', 'event_rule_firing'],
    ['system_event_rule', 'standard_rule'],
    ['system_event_rule_read', 'standard_rule_read'],
    ['system_event_rule_state', 'standard_rule_state'],
    ['system_event_rule_due', 'standard_rule_due']]
  LOOP
    IF to_regclass('public.' || pair[1]) IS NOT NULL AND to_regclass('public.' || pair[2]) IS NULL THEN
      EXECUTE format('ALTER TABLE public.%I RENAME TO %I', pair[1], pair[2]);
    END IF;
  END LOOP;
END $$;

CREATE OR REPLACE FUNCTION public.event_rule_in_effect() RETURNS SETOF public.event_rule LANGUAGE sql STABLE AS $b$
  SELECT t.* FROM public.event_rule t
  WHERE t.namespace = 'local'
     OR (t.namespace = 'builtin' AND NOT EXISTS (
          SELECT 1 FROM public.event_rule l WHERE l.namespace = 'local' AND l.name = t.name))
$b$;
