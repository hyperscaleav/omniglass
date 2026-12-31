-- migrate:up

-- #4413: a check for a cause that failed, or took too long, as an alarm opened
-- is run again by the rule sweep. Its mark names the alarm, how many times the
-- check has been tried again, and when it is next due. All three are empty or
-- zero on a mark that asks for the ordinary check, which an older server still
-- reads as before. No foreign key, so a mark stays a plain insert that waits on
-- no one.
ALTER TABLE public.alarm_root_recheck_due ADD COLUMN IF NOT EXISTS failed_alarm_id uuid;
ALTER TABLE public.alarm_root_recheck_due ADD COLUMN IF NOT EXISTS tries integer NOT NULL DEFAULT 0;
ALTER TABLE public.alarm_root_recheck_due ADD COLUMN IF NOT EXISTS next_try_at timestamp with time zone;
-- One failed check per alarm is looked up by name, and a fleet-wide outage can
-- leave thousands. Only failed marks are in it, so an ordinary mark costs
-- nothing more.
CREATE INDEX IF NOT EXISTS alarm_root_recheck_due_failed_alarm_idx ON public.alarm_root_recheck_due (failed_alarm_id) WHERE failed_alarm_id IS NOT NULL;

-- migrate:down

ALTER TABLE public.alarm_root_recheck_due DROP COLUMN IF EXISTS next_try_at;
ALTER TABLE public.alarm_root_recheck_due DROP COLUMN IF EXISTS tries;
ALTER TABLE public.alarm_root_recheck_due DROP COLUMN IF EXISTS failed_alarm_id;
