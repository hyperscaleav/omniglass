-- migrate:up
-- #3224, #3253: a system event rule is a namespaced catalog entry, bound to
-- standards and systems, no longer owned by one standard. In one forward
-- step, with history intact (every rule, read, streak, due mark and alarm
-- keeps its id and its links):
--   - each rule becomes a local catalog rule (namespace, official) plus a
--     binding to the standard that owned it;
--   - names: a rule keeps its name when no other standard's rule holds it;
--     when two or more standards declared a rule of one name, each becomes
--     <standard>-<rule> (mr55's no-picture-main-display is
--     mr55-no-picture-main-display), or, when a rule already holds that,
--     the first free of <standard>-<rule>-2, -3, ...; every explains list
--     naming it follows;
--   - a rule names the event types it writes: the generic pair rule-fired
--     and rule-cleared for every existing rule, its severity kept, so it
--     still opens the system's alarm; severity becomes optional (a rule with
--     none writes events alone);
--   - the read index is re-keyed off the standard: a rule's own reads
--     (binding_id null) and an overriding binding's (binding_id set), the
--     standard reached through the bindings;
--   - a firing satellite records where a rule holds fired on a system,
--     whether or not it raised an alarm; each open alarm a rule raised
--     becomes its firing, marked from_alarm: it was opened before rules wrote
--     events, so its clear writes no clear event (an end with no start).

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM information_schema.columns
                 WHERE table_schema = 'public' AND table_name = 'system_event_rule' AND column_name = 'standard_id') THEN
    RETURN;
  END IF;

  -- Names held by more than one standard's rule take the standard's name.
  CREATE TEMP TABLE system_event_rule_rename ON COMMIT DROP AS
  SELECT r.id, r.standard_id, r.name AS old_name, s.name || '-' || r.name AS new_name
    FROM public.system_event_rule r JOIN public.standard s ON s.id = r.standard_id
   WHERE r.name IN (SELECT name FROM public.system_event_rule GROUP BY name HAVING count(*) > 1);

  -- A derived name a rule already holds, or another rename took first,
  -- takes the first free suffix.
  DECLARE
    rn record;
    candidate text;
    i int;
  BEGIN
    FOR rn IN SELECT * FROM system_event_rule_rename ORDER BY new_name, id LOOP
      candidate := rn.new_name;
      i := 1;
      WHILE EXISTS (SELECT 1 FROM public.system_event_rule x
                     WHERE x.name = candidate
                       AND x.id NOT IN (SELECT id FROM system_event_rule_rename))
         OR EXISTS (SELECT 1 FROM system_event_rule_rename o WHERE o.id <> rn.id AND o.new_name = candidate) LOOP
        i := i + 1;
        candidate := rn.new_name || '-' || i;
      END LOOP;
      UPDATE system_event_rule_rename SET new_name = candidate WHERE id = rn.id;
    END LOOP;
  END;

  -- An explains list names rules of its own standard: it follows their new names.
  UPDATE public.system_event_rule r
     SET explains = coalesce((
           SELECT array_agg(coalesce(n.new_name, x.e) ORDER BY x.o)
             FROM unnest(r.explains) WITH ORDINALITY AS x(e, o)
             LEFT JOIN system_event_rule_rename n ON n.standard_id = r.standard_id AND n.old_name = x.e), '{}')
   WHERE cardinality(r.explains) > 0;

  UPDATE public.system_event_rule r SET name = n.new_name
    FROM system_event_rule_rename n WHERE n.id = r.id;

  -- Each rule is bound to the standard that owned it.
  INSERT INTO public.system_event_rule_binding (rule_id, standard_id)
  SELECT id, standard_id FROM public.system_event_rule
  ON CONFLICT (rule_id, standard_id) WHERE standard_id IS NOT NULL DO NOTHING;
END $$;

-- A sustain is a duration, as on every rule kind (#3329): the whole seconds
-- a rule held become an interval of the same length.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = 'public' AND table_name = 'system_event_rule' AND column_name = 'fire_sustain_seconds') THEN
    ALTER TABLE public.system_event_rule DROP CONSTRAINT IF EXISTS system_event_rule_fire_sustain_seconds_check;
    ALTER TABLE public.system_event_rule DROP CONSTRAINT IF EXISTS system_event_rule_clear_sustain_seconds_check;
    ALTER TABLE public.system_event_rule ALTER COLUMN fire_sustain_seconds DROP DEFAULT;
    ALTER TABLE public.system_event_rule ALTER COLUMN clear_sustain_seconds DROP DEFAULT;
    ALTER TABLE public.system_event_rule ALTER COLUMN fire_sustain_seconds TYPE interval USING make_interval(secs => fire_sustain_seconds);
    ALTER TABLE public.system_event_rule ALTER COLUMN clear_sustain_seconds TYPE interval USING make_interval(secs => clear_sustain_seconds);
    ALTER TABLE public.system_event_rule RENAME COLUMN fire_sustain_seconds TO fire_sustain;
    ALTER TABLE public.system_event_rule RENAME COLUMN clear_sustain_seconds TO clear_sustain;
    ALTER TABLE public.system_event_rule ALTER COLUMN fire_sustain SET DEFAULT '0'::interval;
    ALTER TABLE public.system_event_rule ALTER COLUMN clear_sustain SET DEFAULT '0'::interval;
    ALTER TABLE public.system_event_rule ADD CONSTRAINT system_event_rule_fire_sustain_check CHECK (fire_sustain >= '0'::interval);
    ALTER TABLE public.system_event_rule ADD CONSTRAINT system_event_rule_clear_sustain_check CHECK (clear_sustain >= '0'::interval);
  END IF;
END $$;

-- The catalog columns.
ALTER TABLE public.system_event_rule ADD COLUMN IF NOT EXISTS namespace text NOT NULL DEFAULT 'local';
ALTER TABLE public.system_event_rule ADD COLUMN IF NOT EXISTS official boolean NOT NULL DEFAULT false;
ALTER TABLE public.system_event_rule ADD COLUMN IF NOT EXISTS fire_event_type_id uuid REFERENCES public.event_type(id);
ALTER TABLE public.system_event_rule ADD COLUMN IF NOT EXISTS clear_event_type_id uuid REFERENCES public.event_type(id);
ALTER TABLE public.system_event_rule ALTER COLUMN severity DROP NOT NULL;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'system_event_rule_namespace_check') THEN
    ALTER TABLE public.system_event_rule ADD CONSTRAINT system_event_rule_namespace_check CHECK (namespace ~ '^[a-z0-9][a-z0-9-]*$');
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'system_event_rule_builtin_official_check') THEN
    ALTER TABLE public.system_event_rule ADD CONSTRAINT system_event_rule_builtin_official_check CHECK (namespace <> 'builtin' OR official);
  END IF;
END $$;

-- The generic pair every existing rule writes. The boot seed owns both types
-- and runs after migrations, so on an upgrade with rules to backfill they are
-- created here first (insert if absent; the next boot's seed takes them over).
INSERT INTO public.event_type (namespace, name, label, description, official)
SELECT 'builtin', v.name, v.label, '', true
  FROM (VALUES ('rule-fired', 'Rule Fired'), ('rule-cleared', 'Rule Cleared')) AS v(name, label)
 WHERE EXISTS (SELECT 1 FROM public.system_event_rule WHERE fire_event_type_id IS NULL)
ON CONFLICT (namespace, name) DO NOTHING;

UPDATE public.system_event_rule
   SET fire_event_type_id = (SELECT id FROM public.event_type WHERE namespace = 'builtin' AND name = 'rule-fired'),
       clear_event_type_id = (SELECT id FROM public.event_type WHERE namespace = 'builtin' AND name = 'rule-cleared')
 WHERE fire_event_type_id IS NULL;

ALTER TABLE public.system_event_rule ALTER COLUMN fire_event_type_id SET NOT NULL;

-- The read index, keyed off the standard.
ALTER TABLE public.system_event_rule_read ADD COLUMN IF NOT EXISTS binding_id uuid
    REFERENCES public.system_event_rule_binding(id) ON DELETE CASCADE;
ALTER TABLE public.system_event_rule_read DROP CONSTRAINT IF EXISTS system_event_rule_read_pkey;
ALTER TABLE public.system_event_rule_read DROP COLUMN IF EXISTS standard_id;
DROP INDEX IF EXISTS public.system_event_rule_read_key_idx;
CREATE UNIQUE INDEX IF NOT EXISTS system_event_rule_read_entry_key
    ON public.system_event_rule_read (rule_id, binding_id, slot_name, key) NULLS NOT DISTINCT;
CREATE INDEX IF NOT EXISTS system_event_rule_read_dispatch_idx ON public.system_event_rule_read (key, slot_name);
CREATE INDEX IF NOT EXISTS system_event_rule_read_binding_idx ON public.system_event_rule_read (binding_id) WHERE binding_id IS NOT NULL;

-- The rule leaves its standard: its name is unique in its namespace.
ALTER TABLE public.system_event_rule DROP CONSTRAINT IF EXISTS system_event_rule_name_key;
ALTER TABLE public.system_event_rule DROP COLUMN IF EXISTS standard_id;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'system_event_rule_namespace_name_key') THEN
    ALTER TABLE public.system_event_rule ADD CONSTRAINT system_event_rule_namespace_name_key UNIQUE (namespace, name);
  END IF;
END $$;

-- The catalog machinery (the search path, #1432).
CREATE OR REPLACE FUNCTION public.system_event_rule_in_effect() RETURNS SETOF public.system_event_rule LANGUAGE sql STABLE AS $b$
  SELECT t.* FROM public.system_event_rule t
  WHERE t.namespace = 'local'
     OR (t.namespace = 'builtin' AND NOT EXISTS (
          SELECT 1 FROM public.system_event_rule l WHERE l.namespace = 'local' AND l.name = t.name))
$b$;
DROP TRIGGER IF EXISTS system_event_rule_local_name_free ON public.system_event_rule;
CREATE TRIGGER system_event_rule_local_name_free BEFORE INSERT OR UPDATE OF name, namespace ON public.system_event_rule
  FOR EACH ROW EXECUTE FUNCTION public.catalog_local_name_free();

-- Where a rule holds fired on a system, one row per binding identity (its
-- member per read slot), alarm or not: what a clear ends.
CREATE TABLE IF NOT EXISTS public.system_event_rule_firing (
    rule_id uuid NOT NULL REFERENCES public.system_event_rule(id) ON DELETE CASCADE,
    system_id uuid NOT NULL REFERENCES public.system(id) ON DELETE CASCADE,
    identity text NOT NULL,
    since timestamp with time zone NOT NULL DEFAULT now(),
    from_alarm boolean NOT NULL DEFAULT false,
    PRIMARY KEY (rule_id, system_id, identity)
);
CREATE INDEX IF NOT EXISTS system_event_rule_firing_system_idx ON public.system_event_rule_firing (system_id);

INSERT INTO public.system_event_rule_firing (rule_id, system_id, identity, since, from_alarm)
SELECT a.system_event_rule_id, a.system_id,
       substr(a.dedup_key, length('standard-rule:' || a.system_event_rule_id::text || ':') + 1), a.raised_at, true
  FROM public.alarm a
 WHERE a.cleared_at IS NULL AND a.system_event_rule_id IS NOT NULL AND a.system_id IS NOT NULL
   AND a.dedup_key LIKE 'standard-rule:' || a.system_event_rule_id::text || ':%'
ON CONFLICT DO NOTHING;

-- migrate:down
-- Back to a rule owned by one standard: each rule returns to the standard of
-- its earliest standard binding (a rule bound to no standard is dropped: a
-- rule with no standard cannot be held), its own reads to that standard. A
-- rule that opens no alarm takes the least severe level and is disabled, so
-- the restored NOT NULL holds and nothing starts paging.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = 'public' AND table_name = 'system_event_rule' AND column_name = 'fire_sustain') THEN
    ALTER TABLE public.system_event_rule DROP CONSTRAINT IF EXISTS system_event_rule_fire_sustain_check;
    ALTER TABLE public.system_event_rule DROP CONSTRAINT IF EXISTS system_event_rule_clear_sustain_check;
    ALTER TABLE public.system_event_rule ALTER COLUMN fire_sustain DROP DEFAULT;
    ALTER TABLE public.system_event_rule ALTER COLUMN clear_sustain DROP DEFAULT;
    ALTER TABLE public.system_event_rule ALTER COLUMN fire_sustain TYPE integer USING ceil(extract(epoch from fire_sustain))::integer;
    ALTER TABLE public.system_event_rule ALTER COLUMN clear_sustain TYPE integer USING ceil(extract(epoch from clear_sustain))::integer;
    ALTER TABLE public.system_event_rule RENAME COLUMN fire_sustain TO fire_sustain_seconds;
    ALTER TABLE public.system_event_rule RENAME COLUMN clear_sustain TO clear_sustain_seconds;
    ALTER TABLE public.system_event_rule ALTER COLUMN fire_sustain_seconds SET DEFAULT 0;
    ALTER TABLE public.system_event_rule ALTER COLUMN clear_sustain_seconds SET DEFAULT 0;
    ALTER TABLE public.system_event_rule ADD CONSTRAINT system_event_rule_fire_sustain_seconds_check CHECK (fire_sustain_seconds >= 0);
    ALTER TABLE public.system_event_rule ADD CONSTRAINT system_event_rule_clear_sustain_seconds_check CHECK (clear_sustain_seconds >= 0);
  END IF;
END $$;
DROP TABLE IF EXISTS public.system_event_rule_firing;
DROP TRIGGER IF EXISTS system_event_rule_local_name_free ON public.system_event_rule;
DROP FUNCTION IF EXISTS public.system_event_rule_in_effect();

ALTER TABLE public.system_event_rule ADD COLUMN IF NOT EXISTS standard_id uuid REFERENCES public.standard(id) ON DELETE CASCADE;
UPDATE public.system_event_rule r SET standard_id = (
    SELECT b.standard_id FROM public.system_event_rule_binding b
     WHERE b.rule_id = r.id AND b.standard_id IS NOT NULL ORDER BY b.created_at, b.id LIMIT 1)
 WHERE r.standard_id IS NULL;
DELETE FROM public.system_event_rule WHERE standard_id IS NULL;
ALTER TABLE public.system_event_rule ALTER COLUMN standard_id SET NOT NULL;
ALTER TABLE public.system_event_rule DROP CONSTRAINT IF EXISTS system_event_rule_namespace_name_key;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'system_event_rule_name_key') THEN
    ALTER TABLE public.system_event_rule ADD CONSTRAINT system_event_rule_name_key UNIQUE (standard_id, name);
  END IF;
END $$;

DELETE FROM public.system_event_rule_read WHERE binding_id IS NOT NULL;
DROP INDEX IF EXISTS public.system_event_rule_read_entry_key;
DROP INDEX IF EXISTS public.system_event_rule_read_dispatch_idx;
DROP INDEX IF EXISTS public.system_event_rule_read_binding_idx;
ALTER TABLE public.system_event_rule_read DROP COLUMN IF EXISTS binding_id;
ALTER TABLE public.system_event_rule_read ADD COLUMN IF NOT EXISTS standard_id uuid REFERENCES public.standard(id) ON DELETE CASCADE;
UPDATE public.system_event_rule_read x SET standard_id = r.standard_id FROM public.system_event_rule r WHERE r.id = x.rule_id;
ALTER TABLE public.system_event_rule_read ALTER COLUMN standard_id SET NOT NULL;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'system_event_rule_read_pkey') THEN
    ALTER TABLE public.system_event_rule_read ADD CONSTRAINT system_event_rule_read_pkey PRIMARY KEY (rule_id, slot_name, key);
  END IF;
END $$;
CREATE INDEX IF NOT EXISTS system_event_rule_read_dispatch_idx ON public.system_event_rule_read (standard_id, slot_name, key);
CREATE INDEX IF NOT EXISTS system_event_rule_read_key_idx ON public.system_event_rule_read (key);

DELETE FROM public.system_event_rule_binding;

UPDATE public.system_event_rule
   SET severity = (SELECT name FROM public.severity_level ORDER BY rank LIMIT 1), enabled = false
 WHERE severity IS NULL;
ALTER TABLE public.system_event_rule ALTER COLUMN severity SET NOT NULL;
ALTER TABLE public.system_event_rule DROP COLUMN IF EXISTS clear_event_type_id;
ALTER TABLE public.system_event_rule DROP COLUMN IF EXISTS fire_event_type_id;
ALTER TABLE public.system_event_rule DROP CONSTRAINT IF EXISTS system_event_rule_builtin_official_check;
ALTER TABLE public.system_event_rule DROP CONSTRAINT IF EXISTS system_event_rule_namespace_check;
ALTER TABLE public.system_event_rule DROP COLUMN IF EXISTS official;
ALTER TABLE public.system_event_rule DROP COLUMN IF EXISTS namespace;
