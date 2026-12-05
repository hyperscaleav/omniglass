-- migrate:up

-- #3211 (epic #3200, Fred's ruling of 2026-12-05): a system's own alarm is
-- snoozed on its identity, (system, dedup_key), as a component's is on
-- (component, dedup_key). The snooze gains the same owner arc the alarm has.
ALTER TABLE public.alarm_snooze ADD COLUMN IF NOT EXISTS system_id uuid REFERENCES public.system(id) ON DELETE CASCADE;
ALTER TABLE public.alarm_snooze DROP CONSTRAINT IF EXISTS alarm_snooze_pkey;
ALTER TABLE public.alarm_snooze ALTER COLUMN component_id DROP NOT NULL;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'alarm_snooze_component_key') THEN
        ALTER TABLE public.alarm_snooze ADD CONSTRAINT alarm_snooze_component_key UNIQUE (component_id, dedup_key);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'alarm_snooze_system_key') THEN
        ALTER TABLE public.alarm_snooze ADD CONSTRAINT alarm_snooze_system_key UNIQUE (system_id, dedup_key);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'alarm_snooze_owner_arc_check') THEN
        ALTER TABLE public.alarm_snooze ADD CONSTRAINT alarm_snooze_owner_arc_check CHECK (
            (component_id IS NOT NULL AND system_id IS NULL) OR (component_id IS NULL AND system_id IS NOT NULL));
    END IF;
END $$;

-- migrate:down

DELETE FROM public.alarm_snooze WHERE component_id IS NULL;
ALTER TABLE public.alarm_snooze DROP CONSTRAINT IF EXISTS alarm_snooze_owner_arc_check;
ALTER TABLE public.alarm_snooze DROP CONSTRAINT IF EXISTS alarm_snooze_system_key;
ALTER TABLE public.alarm_snooze DROP CONSTRAINT IF EXISTS alarm_snooze_component_key;
ALTER TABLE public.alarm_snooze ALTER COLUMN component_id SET NOT NULL;
ALTER TABLE public.alarm_snooze DROP COLUMN IF EXISTS system_id;
ALTER TABLE public.alarm_snooze ADD CONSTRAINT alarm_snooze_pkey PRIMARY KEY (component_id, dedup_key);
