-- migrate:up

-- #3204 (epic #3200, ADR-3200 amending ADR-0050): an alarm may be owned by a
-- system. A standard rule evaluates a system's slots together and raises on the
-- system, so the alarm gains the owner arc event, sample and property value
-- already have: owner_kind names the arc, exactly one of component_id and
-- system_id is set. Every alarm before this one is a component's.
ALTER TABLE public.alarm ADD COLUMN IF NOT EXISTS owner_kind text NOT NULL DEFAULT 'component';
ALTER TABLE public.alarm ADD COLUMN IF NOT EXISTS system_id uuid REFERENCES public.system(id) ON DELETE CASCADE;
ALTER TABLE public.alarm ALTER COLUMN component_id DROP NOT NULL;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'alarm_owner_arc_check') THEN
        ALTER TABLE public.alarm ADD CONSTRAINT alarm_owner_arc_check CHECK (
            (owner_kind = 'component' AND component_id IS NOT NULL AND system_id IS NULL)
            OR (owner_kind = 'system' AND system_id IS NOT NULL AND component_id IS NULL));
    END IF;
END $$;

-- One open alarm per (system, dedup_key), as alarm_open_identity_key holds
-- one per (component, dedup_key); NULLs are distinct there, so a system's
-- alarm never collides with a component's.
CREATE UNIQUE INDEX IF NOT EXISTS alarm_open_system_identity_key
    ON public.alarm (system_id, dedup_key) WHERE cleared_at IS NULL AND system_id IS NOT NULL;

-- A system alarm names the slots it is about, and in each the member it
-- evaluated (a multi-member slot is evaluated once per member, so the member is
-- part of what the alarm is about). The component is kept as an id and named
-- at read time, within the reader's component read; a member deleted leaves
-- the slot named.
CREATE TABLE IF NOT EXISTS public.alarm_slot (
    alarm_id uuid NOT NULL REFERENCES public.alarm(id) ON DELETE CASCADE,
    slot_name text NOT NULL,
    component_id uuid REFERENCES public.component(id) ON DELETE SET NULL,
    PRIMARY KEY (alarm_id, slot_name)
);

-- Open alarms naming a member, so a reassignment finds them by index.
CREATE INDEX IF NOT EXISTS alarm_slot_component_idx ON public.alarm_slot (component_id) WHERE component_id IS NOT NULL;

-- A notification about a system alarm is the system's: the same arc.
ALTER TABLE public.notification ADD COLUMN IF NOT EXISTS system_id uuid REFERENCES public.system(id) ON DELETE CASCADE;
ALTER TABLE public.notification ALTER COLUMN component_id DROP NOT NULL;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'notification_owner_arc_check') THEN
        ALTER TABLE public.notification ADD CONSTRAINT notification_owner_arc_check CHECK (
            (component_id IS NOT NULL AND system_id IS NULL) OR (component_id IS NULL AND system_id IS NOT NULL));
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS notification_system_idx ON public.notification (system_id, created_at DESC) WHERE system_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.notification_system_idx;
ALTER TABLE public.notification DROP CONSTRAINT IF EXISTS notification_owner_arc_check;
DELETE FROM public.notification WHERE component_id IS NULL;
ALTER TABLE public.notification ALTER COLUMN component_id SET NOT NULL;
ALTER TABLE public.notification DROP COLUMN IF EXISTS system_id;
DROP TABLE IF EXISTS public.alarm_slot;
DROP INDEX IF EXISTS public.alarm_open_system_identity_key;
ALTER TABLE public.alarm DROP CONSTRAINT IF EXISTS alarm_owner_arc_check;
DELETE FROM public.alarm WHERE component_id IS NULL;
ALTER TABLE public.alarm ALTER COLUMN component_id SET NOT NULL;
ALTER TABLE public.alarm DROP COLUMN IF EXISTS system_id;
ALTER TABLE public.alarm DROP COLUMN IF EXISTS owner_kind;
