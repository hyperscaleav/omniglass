-- migrate:up

-- #3634 (Epic #3624): what an alarm is quiet under is now read from the
-- power, connection, host and signal relationships, so the marks that ask
-- again (alarm_root_recheck_due, #3663) are made there too, and no longer on
-- component_dependency. The downstream is marked when a live relationship of
-- it is made, ended, made live again, removed, or moved to another end or
-- instance. Removing one that had already ended marks nothing: its end did.
CREATE OR REPLACE FUNCTION public.relationship_root_recheck_mark() RETURNS trigger
LANGUAGE plpgsql AS $f$
DECLARE
  was uuid;
  now_on uuid;
BEGIN
  IF TG_OP <> 'INSERT' AND OLD.ended_at IS NULL THEN
    was := OLD.downstream_component_id;
  END IF;
  IF TG_OP <> 'DELETE' AND NEW.ended_at IS NULL THEN
    now_on := NEW.downstream_component_id;
  END IF;
  IF was IS NOT NULL THEN
    INSERT INTO public.alarm_root_recheck_due (component_id) VALUES (was);
  END IF;
  IF now_on IS NOT NULL AND now_on IS DISTINCT FROM was THEN
    INSERT INTO public.alarm_root_recheck_due (component_id) VALUES (now_on);
  END IF;
  RETURN NULL;
END
$f$;

DROP TRIGGER IF EXISTS power_relationship_root_recheck ON public.power_relationship;
CREATE TRIGGER power_relationship_root_recheck
  AFTER INSERT OR DELETE OR UPDATE OF upstream_component_id, upstream_instance, downstream_component_id, ended_at ON public.power_relationship
  FOR EACH ROW EXECUTE FUNCTION public.relationship_root_recheck_mark();
DROP TRIGGER IF EXISTS connection_relationship_root_recheck ON public.connection_relationship;
CREATE TRIGGER connection_relationship_root_recheck
  AFTER INSERT OR DELETE OR UPDATE OF upstream_component_id, upstream_instance, downstream_component_id, ended_at ON public.connection_relationship
  FOR EACH ROW EXECUTE FUNCTION public.relationship_root_recheck_mark();
DROP TRIGGER IF EXISTS host_relationship_root_recheck ON public.host_relationship;
CREATE TRIGGER host_relationship_root_recheck
  AFTER INSERT OR DELETE OR UPDATE OF upstream_component_id, upstream_instance, downstream_component_id, ended_at ON public.host_relationship
  FOR EACH ROW EXECUTE FUNCTION public.relationship_root_recheck_mark();
DROP TRIGGER IF EXISTS signal_relationship_root_recheck ON public.signal_relationship;
CREATE TRIGGER signal_relationship_root_recheck
  AFTER INSERT OR DELETE OR UPDATE OF upstream_component_id, upstream_instance, downstream_component_id, ended_at ON public.signal_relationship
  FOR EACH ROW EXECUTE FUNCTION public.relationship_root_recheck_mark();

DROP TRIGGER IF EXISTS alarm_root_recheck_delete ON public.component_dependency;
DROP TRIGGER IF EXISTS alarm_root_recheck_update ON public.component_dependency;
DROP FUNCTION IF EXISTS public.alarm_root_recheck_mark();

-- A component with several host dependencies kept its earliest as its one live
-- host relationship, and the others ended before these triggers were here. So
-- every component with an open alarm grouped under another is asked once. An
-- alarm its root still explains stays as it is.
INSERT INTO public.alarm_root_recheck_due (component_id)
SELECT DISTINCT component_id FROM public.alarm
WHERE cleared_at IS NULL AND promoted_at IS NULL AND root_alarm_id IS NOT NULL AND component_id IS NOT NULL;

-- migrate:down

DROP TRIGGER IF EXISTS signal_relationship_root_recheck ON public.signal_relationship;
DROP TRIGGER IF EXISTS host_relationship_root_recheck ON public.host_relationship;
DROP TRIGGER IF EXISTS connection_relationship_root_recheck ON public.connection_relationship;
DROP TRIGGER IF EXISTS power_relationship_root_recheck ON public.power_relationship;
DROP FUNCTION IF EXISTS public.relationship_root_recheck_mark();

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
