-- migrate:up

-- #3656: an alarm opened quiet under its root (root_alarm_id) is told on its
-- own once nothing explains it. A root's row can be deleted with its
-- component or system, and the foreign key then leaves root_alarm_id NULL,
-- which is also what an alarm that never had a root reads. root_gone tells
-- the two apart. A trigger sets it, so no delete path can miss it: the
-- foreign key's own SET NULL is an update and fires it.
ALTER TABLE public.alarm ADD COLUMN IF NOT EXISTS root_gone boolean NOT NULL DEFAULT false;

CREATE OR REPLACE FUNCTION public.alarm_root_gone_mark() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  NEW.root_gone := true;
  RETURN NEW;
END
$f$;

DROP TRIGGER IF EXISTS alarm_root_gone ON public.alarm;
CREATE TRIGGER alarm_root_gone BEFORE UPDATE OF root_alarm_id ON public.alarm
  FOR EACH ROW WHEN (OLD.root_alarm_id IS NOT NULL AND NEW.root_alarm_id IS NULL)
  EXECUTE FUNCTION public.alarm_root_gone_mark();

-- migrate:down

DROP TRIGGER IF EXISTS alarm_root_gone ON public.alarm;
DROP FUNCTION IF EXISTS public.alarm_root_gone_mark();
ALTER TABLE public.alarm DROP COLUMN IF EXISTS root_gone;
