-- migrate:up

-- #3100 (epic #2895, ADR-2895): an alarm explained by an upstream's outage is
-- consequential, linked to its root alarm (the nearest upstream in outage, a
-- chain naming one root). The root's component is read through it. A root
-- deleted with its component leaves the consequence standing as a root of its
-- own rather than deleting history. NULL is a root: every alarm before this.
ALTER TABLE public.alarm
    ADD COLUMN IF NOT EXISTS root_alarm_id uuid REFERENCES public.alarm(id) ON DELETE SET NULL;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'alarm_root_self_check') THEN
        ALTER TABLE public.alarm ADD CONSTRAINT alarm_root_self_check CHECK (root_alarm_id IS DISTINCT FROM id);
    END IF;
END $$;

-- A root's clear reads its consequences, and the queue groups by root.
CREATE INDEX IF NOT EXISTS alarm_root_idx ON public.alarm (root_alarm_id) WHERE root_alarm_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.alarm_root_idx;
ALTER TABLE public.alarm DROP CONSTRAINT IF EXISTS alarm_root_self_check;
ALTER TABLE public.alarm DROP COLUMN IF EXISTS root_alarm_id;
