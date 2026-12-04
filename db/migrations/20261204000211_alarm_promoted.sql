-- migrate:up

-- #3101 (epic #2895, ADR-2895): when a root alarm clears, a consequence still
-- failing once its own rule's fire sustain has run since that clear becomes a
-- root of its own: promoted_at records when. It keeps root_alarm_id, the
-- outage that once explained it, as history; a promoted alarm notifies as a
-- root and may root others. NULL while it is a consequence, or was never one.
ALTER TABLE public.alarm
    ADD COLUMN IF NOT EXISTS promoted_at timestamp with time zone;

-- No CHECK tying it to root_alarm_id: a root deleted with its component
-- sets that NULL (ON DELETE SET NULL) and must not be refused for it.

-- migrate:down

ALTER TABLE public.alarm DROP COLUMN IF EXISTS promoted_at;
