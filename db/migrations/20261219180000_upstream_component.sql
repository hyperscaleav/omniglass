-- migrate:up

-- The component a value came through is named by a neutral word (#3633).
-- A value comes through a component that manages its owner or one that
-- schedules it, and the column that holds that component holds both, so it is
-- called upstream_component_id, the name the relationship tables give the same
-- end. How the component relates (managed by, scheduled by) is read from its
-- relationship, never from the column's name. The same goes for the list a
-- rule firing and its alarm keep of the components behind their values.
-- This is a rename and nothing else: every row keeps its value, each column
-- keeps its type and its place, and an index or a key that lists a column
-- follows it. Each step checks the catalog first, so the file is safe to run
-- twice.

DO $$
DECLARE
  r record;
BEGIN
  FOR r IN SELECT * FROM (VALUES
      ('metric_series', 'managed_by_id', 'upstream_component_id'),
      ('property', 'managed_by_id', 'upstream_component_id'),
      ('event', 'managed_by_id', 'upstream_component_id'),
      ('unmatched_record', 'managed_by_id', 'upstream_component_id'),
      ('component_event_rule_firing', 'managed_by', 'upstream_component_ids'),
      ('system_event_rule_firing', 'managed_by', 'upstream_component_ids'),
      ('alarm', 'managed_by', 'upstream_component_ids')
    ) AS v(tbl, old_name, new_name) LOOP
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = r.tbl AND column_name = r.old_name)
       AND NOT EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = r.tbl AND column_name = r.new_name) THEN
      EXECUTE format('ALTER TABLE public.%I RENAME COLUMN %I TO %I', r.tbl, r.old_name, r.new_name);
    END IF;
  END LOOP;
END $$;

-- The constraints whose generated names carry the old column name.
DO $$
DECLARE
  r record;
BEGIN
  FOR r IN SELECT * FROM (VALUES
      ('unmatched_record', 'unmatched_record_managed_by_id_fkey', 'unmatched_record_upstream_component_id_fkey'),
      ('unmatched_record', 'unmatched_record_managed_by_id_not_null', 'unmatched_record_upstream_component_id_not_null'),
      ('component_event_rule_firing', 'component_event_rule_firing_managed_by_not_null', 'component_event_rule_firing_upstream_component_ids_not_null'),
      ('system_event_rule_firing', 'system_event_rule_firing_managed_by_not_null', 'system_event_rule_firing_upstream_component_ids_not_null'),
      ('alarm', 'alarm_managed_by_not_null', 'alarm_upstream_component_ids_not_null')
    ) AS v(tbl, old_name, new_name) LOOP
    IF EXISTS (SELECT 1 FROM pg_constraint
               WHERE conrelid = format('public.%I', r.tbl)::regclass AND conname = r.old_name)
       AND NOT EXISTS (SELECT 1 FROM pg_constraint
               WHERE conrelid = format('public.%I', r.tbl)::regclass AND conname = r.new_name) THEN
      EXECUTE format('ALTER TABLE public.%I RENAME CONSTRAINT %I TO %I', r.tbl, r.old_name, r.new_name);
    END IF;
  END LOOP;
END $$;

-- The partial indexes the sweep finds the rows that name a component by.
ALTER INDEX IF EXISTS public.component_event_rule_firing_managed_idx RENAME TO component_event_rule_firing_upstream_idx;
ALTER INDEX IF EXISTS public.system_event_rule_firing_managed_idx RENAME TO system_event_rule_firing_upstream_idx;
ALTER INDEX IF EXISTS public.alarm_open_managed_idx RENAME TO alarm_open_upstream_idx;

-- migrate:down

ALTER INDEX IF EXISTS public.alarm_open_upstream_idx RENAME TO alarm_open_managed_idx;
ALTER INDEX IF EXISTS public.system_event_rule_firing_upstream_idx RENAME TO system_event_rule_firing_managed_idx;
ALTER INDEX IF EXISTS public.component_event_rule_firing_upstream_idx RENAME TO component_event_rule_firing_managed_idx;

DO $$
DECLARE
  r record;
BEGIN
  FOR r IN SELECT * FROM (VALUES
      ('unmatched_record', 'unmatched_record_upstream_component_id_fkey', 'unmatched_record_managed_by_id_fkey'),
      ('unmatched_record', 'unmatched_record_upstream_component_id_not_null', 'unmatched_record_managed_by_id_not_null'),
      ('component_event_rule_firing', 'component_event_rule_firing_upstream_component_ids_not_null', 'component_event_rule_firing_managed_by_not_null'),
      ('system_event_rule_firing', 'system_event_rule_firing_upstream_component_ids_not_null', 'system_event_rule_firing_managed_by_not_null'),
      ('alarm', 'alarm_upstream_component_ids_not_null', 'alarm_managed_by_not_null')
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
  r record;
BEGIN
  FOR r IN SELECT * FROM (VALUES
      ('metric_series', 'upstream_component_id', 'managed_by_id'),
      ('property', 'upstream_component_id', 'managed_by_id'),
      ('event', 'upstream_component_id', 'managed_by_id'),
      ('unmatched_record', 'upstream_component_id', 'managed_by_id'),
      ('component_event_rule_firing', 'upstream_component_ids', 'managed_by'),
      ('system_event_rule_firing', 'upstream_component_ids', 'managed_by'),
      ('alarm', 'upstream_component_ids', 'managed_by')
    ) AS v(tbl, old_name, new_name) LOOP
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = r.tbl AND column_name = r.old_name)
       AND NOT EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = r.tbl AND column_name = r.new_name) THEN
      EXECUTE format('ALTER TABLE public.%I RENAME COLUMN %I TO %I', r.tbl, r.old_name, r.new_name);
    END IF;
  END LOOP;
END $$;
