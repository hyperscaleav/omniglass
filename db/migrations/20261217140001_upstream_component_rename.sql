-- migrate:up

-- The component a value came through is its upstream component (ADR-3624,
-- #3633): the one that manages or schedules the value's owner, so the column
-- has a name that fits both. It was called the conduit. This is a rename and
-- nothing else: every row keeps
-- its value, the column keeps its type and its place, and an index or a key
-- that lists the column follows it. Each step checks the catalog first, so the
-- file is safe to run twice and safe on a database that never had the old name.

-- The three columns that carry the component by id on a value.
DO $$
DECLARE
  t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['metric_series', 'property', 'event'] LOOP
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = t AND column_name = 'source_conduit_id')
       AND NOT EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = t AND column_name = 'upstream_component_id') THEN
      EXECUTE format('ALTER TABLE public.%I RENAME COLUMN source_conduit_id TO upstream_component_id', t);
    END IF;
  END LOOP;
END $$;

-- The two identity tables name it too (a later slice removes both tables).
DO $$
DECLARE
  t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['identity_binding', 'unbound_identity'] LOOP
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = t AND column_name = 'conduit_id')
       AND NOT EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = t AND column_name = 'upstream_component_id') THEN
      EXECUTE format('ALTER TABLE public.%I RENAME COLUMN conduit_id TO upstream_component_id', t);
    END IF;
  END LOOP;
END $$;

-- The constraints whose generated names carry the old column name.
DO $$
DECLARE
  r record;
BEGIN
  FOR r IN SELECT * FROM (VALUES
      ('identity_binding', 'identity_binding_conduit_id_fkey', 'identity_binding_upstream_component_id_fkey'),
      ('identity_binding', 'identity_binding_conduit_id_not_null', 'identity_binding_upstream_component_id_not_null'),
      ('unbound_identity', 'unbound_identity_conduit_id_fkey', 'unbound_identity_upstream_component_id_fkey'),
      ('unbound_identity', 'unbound_identity_conduit_id_not_null', 'unbound_identity_upstream_component_id_not_null')
    ) AS v(tbl, old_name, new_name) LOOP
    IF EXISTS (SELECT 1 FROM pg_constraint
               WHERE conrelid = format('public.%I', r.tbl)::regclass AND conname = r.old_name)
       AND NOT EXISTS (SELECT 1 FROM pg_constraint
               WHERE conrelid = format('public.%I', r.tbl)::regclass AND conname = r.new_name) THEN
      EXECUTE format('ALTER TABLE public.%I RENAME CONSTRAINT %I TO %I', r.tbl, r.old_name, r.new_name);
    END IF;
  END LOOP;
END $$;

-- migrate:down

DO $$
DECLARE
  r record;
BEGIN
  FOR r IN SELECT * FROM (VALUES
      ('identity_binding', 'identity_binding_upstream_component_id_fkey', 'identity_binding_conduit_id_fkey'),
      ('identity_binding', 'identity_binding_upstream_component_id_not_null', 'identity_binding_conduit_id_not_null'),
      ('unbound_identity', 'unbound_identity_upstream_component_id_fkey', 'unbound_identity_conduit_id_fkey'),
      ('unbound_identity', 'unbound_identity_upstream_component_id_not_null', 'unbound_identity_conduit_id_not_null')
    ) AS v(tbl, old_name, new_name) LOOP
    IF EXISTS (SELECT 1 FROM pg_constraint
               WHERE conrelid = format('public.%I', r.tbl)::regclass AND conname = r.old_name)
       AND NOT EXISTS (SELECT 1 FROM pg_constraint
               WHERE conrelid = format('public.%I', r.tbl)::regclass AND conname = r.new_name) THEN
      EXECUTE format('ALTER TABLE public.%I RENAME CONSTRAINT %I TO %I', r.tbl, r.old_name, r.new_name);
    END IF;
  END LOOP;
END $$;

DO $$
DECLARE
  t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['identity_binding', 'unbound_identity'] LOOP
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = t AND column_name = 'upstream_component_id')
       AND NOT EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = t AND column_name = 'conduit_id') THEN
      EXECUTE format('ALTER TABLE public.%I RENAME COLUMN upstream_component_id TO conduit_id', t);
    END IF;
  END LOOP;
END $$;

DO $$
DECLARE
  t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['metric_series', 'property', 'event'] LOOP
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = t AND column_name = 'upstream_component_id')
       AND NOT EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = t AND column_name = 'source_conduit_id') THEN
      EXECUTE format('ALTER TABLE public.%I RENAME COLUMN upstream_component_id TO source_conduit_id', t);
    END IF;
  END LOOP;
END $$;
