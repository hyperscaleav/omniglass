-- migrate:up

-- Every alarm has an event (#4196): the alarm names the event that opened it, so
-- the event is one read by its id away. An alarm raised before this upgrade names
-- none, and every reader copes with that. The event is written after its alarm,
-- which it names too, so the key is checked at the commit: an alarm that names an
-- event nobody wrote does not commit. Deleting an event clears the name, and the
-- index is how that delete finds the alarm. The key is NOT VALID because the column is
-- new and holds nothing to check: every write from here on is held to it, and the
-- upgrade does not read every alarm while it holds up writes to the event table.
ALTER TABLE public.alarm ADD COLUMN IF NOT EXISTS opening_event_id bigint;
DO $$
BEGIN
    ALTER TABLE public.alarm ADD CONSTRAINT alarm_opening_event_id_fkey
        FOREIGN KEY (opening_event_id) REFERENCES public.event(id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED NOT VALID;
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;
CREATE INDEX IF NOT EXISTS alarm_opening_event_idx ON public.alarm USING btree (opening_event_id) WHERE opening_event_id IS NOT NULL;

-- The event a rule wrote when it fired. An alarm opened later on the same firing
-- (a severity turned on) names it, and no second event is written. A plain id, no
-- key: a firing whose event is gone, or that began before this upgrade, is looked
-- up another way (firingEvent).
ALTER TABLE public.component_event_rule_firing ADD COLUMN IF NOT EXISTS fire_event_id bigint;
ALTER TABLE public.system_event_rule_firing ADD COLUMN IF NOT EXISTS fire_event_id bigint;

-- migrate:down

ALTER TABLE public.system_event_rule_firing DROP COLUMN IF EXISTS fire_event_id;
ALTER TABLE public.component_event_rule_firing DROP COLUMN IF EXISTS fire_event_id;
DROP INDEX IF EXISTS public.alarm_opening_event_idx;
ALTER TABLE public.alarm DROP COLUMN IF EXISTS opening_event_id;
