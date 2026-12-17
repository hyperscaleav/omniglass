-- migrate:up

-- #3663: an alarm kept quiet under a root (alarm.root_alarm_id) stays quiet
-- only while that root still explains it. When a relationship is removed or
-- changed, the open alarms below its dependent must be checked again. The
-- dependent's component is marked here by a trigger, so no path that removes
-- a relationship can miss it (the API, a component delete's cascade, a
-- proposal accept). The rule sweep reads the marks and checks the alarms. No
-- key and no foreign key, so a mark is a plain insert that waits on no one.
CREATE TABLE IF NOT EXISTS public.alarm_root_recheck_due (
    component_id uuid NOT NULL,
    marked_at timestamp with time zone NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS alarm_root_recheck_due_component_idx ON public.alarm_root_recheck_due (component_id);

CREATE OR REPLACE FUNCTION public.alarm_root_recheck_mark() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.alarm_root_recheck_due (component_id) VALUES (OLD.component_id);
  RETURN NULL;
END
$f$;

DROP TRIGGER IF EXISTS alarm_root_recheck_delete ON public.component_dependency;
CREATE TRIGGER alarm_root_recheck_delete AFTER DELETE ON public.component_dependency
  FOR EACH ROW EXECUTE FUNCTION public.alarm_root_recheck_mark();

DROP TRIGGER IF EXISTS alarm_root_recheck_update ON public.component_dependency;
CREATE TRIGGER alarm_root_recheck_update AFTER UPDATE OF upstream_id, kind, port, outlet ON public.component_dependency
  FOR EACH ROW EXECUTE FUNCTION public.alarm_root_recheck_mark();

-- migrate:down

DROP TRIGGER IF EXISTS alarm_root_recheck_update ON public.component_dependency;
DROP TRIGGER IF EXISTS alarm_root_recheck_delete ON public.component_dependency;
DROP FUNCTION IF EXISTS public.alarm_root_recheck_mark();
DROP TABLE IF EXISTS public.alarm_root_recheck_due;
