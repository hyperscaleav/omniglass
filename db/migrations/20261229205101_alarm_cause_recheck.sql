-- migrate:up

-- #4174 (ADR-4174): an alarm grouped under another now says which rule linked it,
-- its direct cause and the relationship between them, and a rule has a time
-- limit. An alarm grouped before this upgrade says none of it. Every component
-- with an open one is marked here, and the next rule sweep asks again: an alarm
-- its root can still cause gets its cause written, and one that opened longer
-- after its cause than the limit stands alone and is told once. A mark is only a
-- question, so running this twice asks twice and changes nothing more. A cleared
-- alarm is history and stays as it was.
INSERT INTO public.alarm_root_recheck_due (component_id)
SELECT DISTINCT component_id FROM public.alarm
WHERE cleared_at IS NULL AND promoted_at IS NULL AND root_alarm_id IS NOT NULL AND component_id IS NOT NULL;

-- migrate:down

-- Nothing to undo: the sweep uses the marks up.
