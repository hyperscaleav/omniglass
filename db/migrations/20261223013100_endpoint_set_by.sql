-- migrate:up

-- A value a component's own outpost read is proof of what the component is
-- (#3889, ADR-3889.2), but only as much as where the outpost read it from.
-- Whoever may edit an endpoint can aim it at a host that answers with another
-- device's serial number. So an endpoint says who last set it up: the person
-- who made or edited it, and a reading through it is that person's word.

-- Who last made or edited the endpoint: their user id. Null when nobody known
-- did (the lab seed, a write from config, an endpoint from before this). No
-- foreign key: a purged person's endpoint keeps the id, and so stays their
-- word, as match_value.declared_by does. Nullable with no default, so the add
-- rewrites nothing.
ALTER TABLE public.endpoint ADD COLUMN IF NOT EXISTS set_by uuid;
CREATE INDEX IF NOT EXISTS endpoint_set_by_idx ON public.endpoint (set_by) WHERE set_by IS NOT NULL;

-- The values the people named typed, as before, and what the components whose
-- endpoints they set up report, since that is their word too.
CREATE OR REPLACE FUNCTION public.match_due_typists(people uuid[]) RETURNS void
LANGUAGE sql AS $f$
  INSERT INTO public.match_due (component_id, system_id, field_key_id, said_value)
  SELECT v.component_id, v.system_id, v.key_id, v.value FROM public.match_value v
  WHERE v.declared_by IS NOT NULL AND (people IS NULL OR v.declared_by = ANY(people))
  UNION
  SELECT v.component_id, NULL, v.key_id, v.value FROM public.endpoint e
  JOIN public.match_value v ON v.component_id = e.component AND NOT v.declared
  WHERE e.set_by IS NOT NULL AND (people IS NULL OR e.set_by = ANY(people));
$f$;

-- An endpoint made, gone, or set up by someone else: what its component
-- reports is looked at again, and the records that compared equal to it.
CREATE OR REPLACE FUNCTION public.match_due_endpoint() RETURNS trigger
LANGUAGE plpgsql AS $f$
DECLARE c uuid;
BEGIN
  FOR c IN SELECT OLD.component WHERE TG_OP <> 'INSERT' UNION SELECT NEW.component WHERE TG_OP <> 'DELETE' LOOP
    INSERT INTO public.match_due (component_id, system_id, field_key_id, said_value)
    SELECT v.component_id, NULL, v.key_id, v.value FROM public.match_value v WHERE v.component_id = c AND NOT v.declared;
  END LOOP;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_endpoint ON public.endpoint;
CREATE TRIGGER match_due_endpoint AFTER UPDATE OF set_by, component ON public.endpoint
  FOR EACH ROW WHEN (OLD.set_by IS DISTINCT FROM NEW.set_by OR OLD.component IS DISTINCT FROM NEW.component)
  EXECUTE FUNCTION public.match_due_endpoint();
DROP TRIGGER IF EXISTS match_due_endpoint_added ON public.endpoint;
CREATE TRIGGER match_due_endpoint_added AFTER INSERT ON public.endpoint
  FOR EACH ROW WHEN (NEW.set_by IS NOT NULL) EXECUTE FUNCTION public.match_due_endpoint();
DROP TRIGGER IF EXISTS match_due_endpoint_gone ON public.endpoint;
CREATE TRIGGER match_due_endpoint_gone AFTER DELETE ON public.endpoint
  FOR EACH ROW WHEN (OLD.set_by IS NOT NULL) EXECUTE FUNCTION public.match_due_endpoint();

-- migrate:down

DROP TRIGGER IF EXISTS match_due_endpoint_gone ON public.endpoint;
DROP TRIGGER IF EXISTS match_due_endpoint_added ON public.endpoint;
DROP TRIGGER IF EXISTS match_due_endpoint ON public.endpoint;
DROP FUNCTION IF EXISTS public.match_due_endpoint();
CREATE OR REPLACE FUNCTION public.match_due_typists(people uuid[]) RETURNS void
LANGUAGE sql AS $f$
  INSERT INTO public.match_due (component_id, system_id, field_key_id, said_value)
  SELECT v.component_id, v.system_id, v.key_id, v.value FROM public.match_value v
  WHERE v.declared_by IS NOT NULL AND (people IS NULL OR v.declared_by = ANY(people));
$f$;
DROP INDEX IF EXISTS public.endpoint_set_by_idx;
ALTER TABLE public.endpoint DROP COLUMN IF EXISTS set_by;
