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

-- Who set up the component's endpoints when the outpost read the value: the
-- user ids, null when nobody known had. A reading stays their word after the
-- endpoint goes or is set up again, until the outpost reads the value again,
-- so a reading taken through an endpoint aimed at another host never becomes
-- proof by the endpoint changing under it. The match reads it beside who sets
-- the endpoints up now. Nullable with no default, so the add rewrites nothing.
ALTER TABLE public.match_value ADD COLUMN IF NOT EXISTS polled_through uuid[];
CREATE INDEX IF NOT EXISTS match_value_polled_through_idx ON public.match_value USING gin (polled_through) WHERE polled_through IS NOT NULL;

-- The values the people named typed, as before, and what the components whose
-- endpoints they set up report, or reported through one, since that is their
-- word too. A component's reported values take one mark for the component,
-- which brings every value it has, so a role edit, which names nobody, marks
-- each such component once: a re-match of every component someone known set
-- up an endpoint of. It is the accepted cost of a rare write, as it is for the
-- typed values.
CREATE OR REPLACE FUNCTION public.match_due_typists(people uuid[]) RETURNS void
LANGUAGE sql AS $f$
  INSERT INTO public.match_due (component_id, system_id, field_key_id, said_value)
  SELECT v.component_id, v.system_id, v.key_id, v.value FROM public.match_value v
  WHERE v.declared_by IS NOT NULL AND (people IS NULL OR v.declared_by = ANY(people))
  UNION
  SELECT e.component, NULL, NULL, NULL FROM public.endpoint e
  WHERE e.set_by IS NOT NULL AND (people IS NULL OR e.set_by = ANY(people))
    AND EXISTS (SELECT 1 FROM public.match_value v WHERE v.component_id = e.component AND NOT v.declared)
  UNION
  SELECT v.component_id, NULL, NULL, NULL FROM public.match_value v
  WHERE v.polled_through IS NOT NULL AND (people IS NULL OR v.polled_through && people);
$f$;

-- An endpoint made, gone, or set up by someone else: its component is looked
-- at again, which brings what it reports and the records that compared equal
-- to it.
CREATE OR REPLACE FUNCTION public.match_due_endpoint() RETURNS trigger
LANGUAGE plpgsql AS $f$
DECLARE c uuid;
BEGIN
  FOR c IN SELECT OLD.component WHERE TG_OP <> 'INSERT' UNION SELECT NEW.component WHERE TG_OP <> 'DELETE' LOOP
    INSERT INTO public.match_due (component_id, system_id, field_key_id, said_value)
    SELECT c, NULL, NULL, NULL WHERE EXISTS (SELECT 1 FROM public.match_value v WHERE v.component_id = c AND NOT v.declared);
  END LOOP;
  RETURN NULL;
END
$f$;

-- A value is looked at again when who set up the endpoints it was read through
-- changes too.
DROP TRIGGER IF EXISTS match_due_value_changed ON public.match_value;
CREATE TRIGGER match_due_value_changed AFTER UPDATE OF value, declared_by, polled, polled_through ON public.match_value
  FOR EACH ROW WHEN (OLD.value IS DISTINCT FROM NEW.value OR OLD.declared_by IS DISTINCT FROM NEW.declared_by
    OR OLD.polled IS DISTINCT FROM NEW.polled OR OLD.polled_through IS DISTINCT FROM NEW.polled_through)
  EXECUTE FUNCTION public.match_due_value();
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
DROP TRIGGER IF EXISTS match_due_value_changed ON public.match_value;
CREATE TRIGGER match_due_value_changed AFTER UPDATE OF value, declared_by, polled ON public.match_value
  FOR EACH ROW WHEN (OLD.value IS DISTINCT FROM NEW.value OR OLD.declared_by IS DISTINCT FROM NEW.declared_by OR OLD.polled IS DISTINCT FROM NEW.polled)
  EXECUTE FUNCTION public.match_due_value();
DROP INDEX IF EXISTS public.match_value_polled_through_idx;
ALTER TABLE public.match_value DROP COLUMN IF EXISTS polled_through;
CREATE OR REPLACE FUNCTION public.match_due_typists(people uuid[]) RETURNS void
LANGUAGE sql AS $f$
  INSERT INTO public.match_due (component_id, system_id, field_key_id, said_value)
  SELECT v.component_id, v.system_id, v.key_id, v.value FROM public.match_value v
  WHERE v.declared_by IS NOT NULL AND (people IS NULL OR v.declared_by = ANY(people));
$f$;
DROP INDEX IF EXISTS public.endpoint_set_by_idx;
ALTER TABLE public.endpoint DROP COLUMN IF EXISTS set_by;
