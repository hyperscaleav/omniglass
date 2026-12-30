-- migrate:up

-- #4166: a component's outage can explain the switch port it is plugged into.
-- When that component is deleted, the port's alarm must be checked again. The
-- mark on the component itself no longer leads there, since its connections went
-- with it, so the component that has the port is marked too. While the
-- component is still there, its own mark is enough.
CREATE OR REPLACE FUNCTION public.connection_edge_recheck_mark() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.alarm_root_recheck_due (component_id) VALUES (OLD.dependent_component_id);
  IF TG_OP = 'DELETE' AND OLD.provider_port <> ''
     AND NOT EXISTS (SELECT 1 FROM public.component c WHERE c.id = OLD.dependent_component_id) THEN
    INSERT INTO public.alarm_root_recheck_due (component_id) VALUES (OLD.provider_component_id);
  END IF;
  RETURN NULL;
END
$f$;

-- migrate:down

CREATE OR REPLACE FUNCTION public.connection_edge_recheck_mark() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.alarm_root_recheck_due (component_id) VALUES (OLD.dependent_component_id);
  RETURN NULL;
END
$f$;
