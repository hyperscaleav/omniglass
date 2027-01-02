-- migrate:up

-- The pair of values a grouped alarm was linked by: its own, and the one the rule
-- looked for at the other end of the relationship (#4591). On its own, so the
-- lock on alarm is held for no longer than adding two empty columns takes.
ALTER TABLE public.alarm
    ADD COLUMN IF NOT EXISTS cause_event_key text,
    ADD COLUMN IF NOT EXISTS cause_related_key text;

-- migrate:down
ALTER TABLE public.alarm DROP COLUMN IF EXISTS cause_event_key, DROP COLUMN IF EXISTS cause_related_key;
