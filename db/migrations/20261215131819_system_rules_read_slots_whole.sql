-- migrate:up

-- #3696 (feature #3645): system rules read every component, slot and
-- calculated value in a system, and bind at the platform.

-- The read index says what a row reaches: a key on a named slot's members
-- (one at a time or as a list, 'slot'), on every member of the system
-- ('member', slot_name empty), or on the system itself ('system', slot_name
-- empty). Every row before this one is a named slot's.
ALTER TABLE public.system_event_rule_read ADD COLUMN IF NOT EXISTS reach text NOT NULL DEFAULT 'slot';
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'system_event_rule_read_reach_check') THEN
    ALTER TABLE public.system_event_rule_read ADD CONSTRAINT system_event_rule_read_reach_check
      CHECK (reach IN ('slot', 'member', 'system') AND (reach = 'slot') = (slot_name <> ''));
  END IF;
END $$;
DROP INDEX IF EXISTS public.system_event_rule_read_entry_key;
CREATE UNIQUE INDEX IF NOT EXISTS system_event_rule_read_reach_key
    ON public.system_event_rule_read (rule_id, binding_id, reach, slot_name, key) NULLS NOT DISTINCT;
CREATE INDEX IF NOT EXISTS system_event_rule_read_reach_idx
    ON public.system_event_rule_read (reach, key) WHERE reach <> 'slot';

-- A third binding point, the platform, below standard and system: a rule
-- bound there applies to every system.
ALTER TABLE public.system_event_rule_binding ADD COLUMN IF NOT EXISTS platform boolean NOT NULL DEFAULT false;
ALTER TABLE public.system_event_rule_binding DROP CONSTRAINT IF EXISTS system_event_rule_binding_point_check;
ALTER TABLE public.system_event_rule_binding ADD CONSTRAINT system_event_rule_binding_point_check
    CHECK (num_nonnulls(standard_id, system_id) + platform::int = 1);
CREATE UNIQUE INDEX IF NOT EXISTS system_event_rule_binding_platform_key
    ON public.system_event_rule_binding (rule_id) WHERE platform;

-- An alarm names each component behind it, one row each, with the slot it
-- fills: the row gets its own id, and a slot may hold several rows. A row
-- naming no member names the slot alone; one with an empty slot_name names a
-- member that fills no slot.
ALTER TABLE public.alarm_slot ADD COLUMN IF NOT EXISTS id uuid NOT NULL DEFAULT uuidv7();
ALTER TABLE public.alarm_slot DROP CONSTRAINT IF EXISTS alarm_slot_pkey;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'alarm_slot_id_pkey') THEN
    ALTER TABLE public.alarm_slot ADD CONSTRAINT alarm_slot_id_pkey PRIMARY KEY (id);
  END IF;
END $$;
CREATE INDEX IF NOT EXISTS alarm_slot_alarm_idx ON public.alarm_slot (alarm_id, slot_name);

-- migrate:down

DROP INDEX IF EXISTS public.alarm_slot_alarm_idx;
ALTER TABLE public.alarm_slot DROP CONSTRAINT IF EXISTS alarm_slot_id_pkey;
DELETE FROM public.alarm_slot a USING public.alarm_slot b
 WHERE a.alarm_id = b.alarm_id AND a.slot_name = b.slot_name AND a.id > b.id;
DELETE FROM public.alarm_slot WHERE slot_name = '';
ALTER TABLE public.alarm_slot DROP COLUMN IF EXISTS id;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'alarm_slot_pkey') THEN
    ALTER TABLE public.alarm_slot ADD CONSTRAINT alarm_slot_pkey PRIMARY KEY (alarm_id, slot_name);
  END IF;
END $$;

DROP INDEX IF EXISTS public.system_event_rule_binding_platform_key;
DELETE FROM public.system_event_rule_binding WHERE platform;
ALTER TABLE public.system_event_rule_binding DROP CONSTRAINT IF EXISTS system_event_rule_binding_point_check;
ALTER TABLE public.system_event_rule_binding DROP COLUMN IF EXISTS platform;
ALTER TABLE public.system_event_rule_binding ADD CONSTRAINT system_event_rule_binding_point_check
    CHECK (num_nonnulls(standard_id, system_id) = 1);

DROP INDEX IF EXISTS public.system_event_rule_read_reach_idx;
DROP INDEX IF EXISTS public.system_event_rule_read_reach_key;
DELETE FROM public.system_event_rule_read WHERE reach <> 'slot';
ALTER TABLE public.system_event_rule_read DROP CONSTRAINT IF EXISTS system_event_rule_read_reach_check;
ALTER TABLE public.system_event_rule_read DROP COLUMN IF EXISTS reach;
CREATE UNIQUE INDEX IF NOT EXISTS system_event_rule_read_entry_key
    ON public.system_event_rule_read (rule_id, binding_id, slot_name, key) NULLS NOT DISTINCT;
