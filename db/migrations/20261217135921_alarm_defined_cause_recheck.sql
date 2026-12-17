-- migrate:up

-- #3737 (ADR-3737): an alarm is now caused by another only where a defined
-- cause says it can be. An earlier release grouped every open alarm below an
-- outage, a worn lamp under a switch included, and told nobody. Every component
-- with an open alarm grouped under another is marked here, and the next rule
-- sweep asks again: an alarm its root can still cause stays as it is, and any
-- other stands alone and is told once. A mark is only a question, so running
-- this twice asks twice and changes nothing more.
INSERT INTO public.alarm_root_recheck_due (component_id)
SELECT DISTINCT component_id FROM public.alarm
WHERE cleared_at IS NULL AND promoted_at IS NULL AND root_alarm_id IS NOT NULL AND component_id IS NOT NULL;

-- migrate:down

-- Nothing to undo: the sweep uses the marks up.
