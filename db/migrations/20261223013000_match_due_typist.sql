-- migrate:up

-- A typed value links a record only while its typist could make the link by
-- hand (#3889, ADR-3889.2). So whatever changes what a person may do marks
-- due the values they typed: a grant given or taken, a group joined or left,
-- the person turned off, archived or purged, or a role that allows something
-- else. The pass then holds each link on their word to what they may do now.

-- The values a person typed, found by who typed them. Only typed rows carry
-- one, so the index is small.
CREATE INDEX IF NOT EXISTS match_value_declared_by_idx ON public.match_value (declared_by) WHERE declared_by IS NOT NULL;

-- Marks due each value the people named typed, and the records that compared
-- equal to it, as a change of the value does (match_due_value). Null names
-- everyone who typed anything.
CREATE OR REPLACE FUNCTION public.match_due_typists(people uuid[]) RETURNS void
LANGUAGE sql AS $f$
  INSERT INTO public.match_due (component_id, system_id, field_key_id, said_value)
  SELECT v.component_id, v.system_id, v.key_id, v.value FROM public.match_value v
  WHERE v.declared_by IS NOT NULL AND (people IS NULL OR v.declared_by = ANY(people));
$f$;

-- A grant to a person, or to a group: everyone in it.
CREATE OR REPLACE FUNCTION public.match_due_grant() RETURNS trigger
LANGUAGE plpgsql AS $f$
DECLARE g record;
BEGIN
  FOR g IN SELECT * FROM (SELECT OLD.user_id, OLD.group_id WHERE TG_OP <> 'INSERT'
                          UNION ALL SELECT NEW.user_id, NEW.group_id WHERE TG_OP <> 'DELETE') x(user_id, group_id) LOOP
    PERFORM public.match_due_typists(array(
      SELECT g.user_id WHERE g.user_id IS NOT NULL
      UNION SELECT m.user_id FROM public.user_group_member m WHERE g.group_id IS NOT NULL AND m.group_id = g.group_id));
  END LOOP;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_grant ON public.user_grant;
CREATE TRIGGER match_due_grant AFTER INSERT OR UPDATE OR DELETE ON public.user_grant
  FOR EACH ROW EXECUTE FUNCTION public.match_due_grant();

-- A person joins or leaves a group, and so gains or loses its grants.
CREATE OR REPLACE FUNCTION public.match_due_group_member() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  IF TG_OP <> 'INSERT' THEN
    PERFORM public.match_due_typists(ARRAY[OLD.user_id]);
  END IF;
  IF TG_OP <> 'DELETE' THEN
    PERFORM public.match_due_typists(ARRAY[NEW.user_id]);
  END IF;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_group_member ON public.user_group_member;
CREATE TRIGGER match_due_group_member AFTER INSERT OR UPDATE OR DELETE ON public.user_group_member
  FOR EACH ROW EXECUTE FUNCTION public.match_due_group_member();

-- A person turned off or on, archived or restored, or purged.
CREATE OR REPLACE FUNCTION public.match_due_person() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  PERFORM public.match_due_typists(ARRAY[OLD.id]);
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_person ON public.users;
CREATE TRIGGER match_due_person AFTER UPDATE OF active, archived_at ON public.users
  FOR EACH ROW WHEN (OLD.active IS DISTINCT FROM NEW.active OR OLD.archived_at IS DISTINCT FROM NEW.archived_at)
  EXECUTE FUNCTION public.match_due_person();
DROP TRIGGER IF EXISTS match_due_person_gone ON public.users;
CREATE TRIGGER match_due_person_gone AFTER DELETE ON public.users
  FOR EACH ROW EXECUTE FUNCTION public.match_due_person();

-- A role that allows something else changes what everyone holding it may do.
-- Roles change rarely, so every typed value is marked. The boot seed's upsert
-- of a role that did not change marks nothing.
CREATE OR REPLACE FUNCTION public.match_due_role() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  PERFORM public.match_due_typists(NULL);
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_role ON public.role;
CREATE TRIGGER match_due_role AFTER UPDATE ON public.role
  FOR EACH ROW WHEN (OLD.permissions IS DISTINCT FROM NEW.permissions OR OLD.inherits IS DISTINCT FROM NEW.inherits
    OR OLD.name IS DISTINCT FROM NEW.name OR OLD.namespace IS DISTINCT FROM NEW.namespace)
  EXECUTE FUNCTION public.match_due_role();
DROP TRIGGER IF EXISTS match_due_role_added ON public.role;
CREATE TRIGGER match_due_role_added AFTER INSERT OR DELETE ON public.role
  FOR EACH ROW EXECUTE FUNCTION public.match_due_role();

-- migrate:down

DROP TRIGGER IF EXISTS match_due_role_added ON public.role;
DROP TRIGGER IF EXISTS match_due_role ON public.role;
DROP FUNCTION IF EXISTS public.match_due_role();
DROP TRIGGER IF EXISTS match_due_person_gone ON public.users;
DROP TRIGGER IF EXISTS match_due_person ON public.users;
DROP FUNCTION IF EXISTS public.match_due_person();
DROP TRIGGER IF EXISTS match_due_group_member ON public.user_group_member;
DROP FUNCTION IF EXISTS public.match_due_group_member();
DROP TRIGGER IF EXISTS match_due_grant ON public.user_grant;
DROP FUNCTION IF EXISTS public.match_due_grant();
DROP FUNCTION IF EXISTS public.match_due_typists(uuid[]);
DROP INDEX IF EXISTS public.match_value_declared_by_idx;
