-- migrate:up

-- #4165: a connection is a relationship type like any other, so it is read,
-- made and ended through the relationship routes. Its table gains how it was
-- made, its writes go to relationship_history, and it joins the relationship
-- view.

-- How it was made. connection_claim says who relies on a live connection and
-- goes when it ends, so it cannot say this. A connection moved in from the old
-- links was made by an accepted proposal when one of that shape is on record,
-- and by hand otherwise: the old links had no other way in.
ALTER TABLE public.connection_relationship ADD COLUMN IF NOT EXISTS by text;
UPDATE public.connection_relationship c SET by = CASE
    WHEN EXISTS (SELECT 1 FROM public.connection_claim m WHERE m.connection_id = c.id AND m.source = 'proposal') THEN 'proposal'
    WHEN EXISTS (SELECT 1 FROM public.dependency_proposal p WHERE p.state = 'accepted'
      AND p.component_id = c.to_component_id AND p.upstream_id = c.from_component_id
      AND p.kind = CASE c.kind WHEN 'power-cord' THEN 'power' WHEN 'network-link' THEN 'path' END
      AND coalesce(nullif(p.outlet, ''), p.port) = coalesce(c.from_port, '')) THEN 'proposal'
    ELSE 'hand' END
WHERE by IS NULL;
ALTER TABLE public.connection_relationship ALTER COLUMN by SET NOT NULL;
ALTER TABLE public.connection_relationship DROP CONSTRAINT IF EXISTS connection_relationship_by_check;
ALTER TABLE public.connection_relationship ADD CONSTRAINT connection_relationship_by_check
    CHECK (by IN ('hand', 'proposal', 'match', 'derived', 'seed'));

-- The history of the connections there are: each was made, and some have
-- ended. A second run finds them written.
INSERT INTO public.relationship_history (relationship_type, relationship_id, change, at,
    upstream_kind, upstream_id, upstream_name, upstream_instance,
    downstream_kind, downstream_id, downstream_name, downstream_instance, by, ended_at, extra)
SELECT 'connection', c.id, x.change, x.at,
    'component', c.from_component_id, f.name, c.from_port,
    'component', c.to_component_id, d.name, c.to_port, c.by, x.ended_at, jsonb_build_object('kind', c.kind)
FROM public.connection_relationship c
JOIN public.component f ON f.id = c.from_component_id
JOIN public.component d ON d.id = c.to_component_id
CROSS JOIN LATERAL (
    SELECT 'created' AS change, c.created_at AS at, NULL::timestamptz AS ended_at
    UNION ALL SELECT 'ended', c.ended_at, c.ended_at WHERE c.ended_at IS NOT NULL) x
WHERE NOT EXISTS (SELECT 1 FROM public.relationship_history h WHERE h.relationship_id = c.id)
ORDER BY x.at, c.id;

CREATE OR REPLACE FUNCTION public.connection_relationship_history() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    r public.connection_relationship;
    last public.relationship_history;
    up_name text;
    down_name text;
    change text;
BEGIN
    IF TG_OP = 'DELETE' THEN
        r := OLD;
        change := 'deleted';
        SELECT * INTO last FROM public.relationship_history h
            WHERE h.relationship_id = r.id ORDER BY h.id DESC LIMIT 1;
        up_name := last.upstream_name;
        down_name := last.downstream_name;
    ELSE
        r := NEW;
        IF TG_OP = 'INSERT' THEN
            change := 'created';
        ELSIF OLD.ended_at IS NULL AND NEW.ended_at IS NOT NULL THEN
            change := 'ended';
        ELSE
            change := 'updated';
        END IF;
        SELECT name INTO up_name FROM public.component WHERE id = r.from_component_id;
        SELECT name INTO down_name FROM public.component WHERE id = r.to_component_id;
    END IF;
    INSERT INTO public.relationship_history (relationship_type, relationship_id, change,
        upstream_kind, upstream_id, upstream_name, upstream_instance,
        downstream_kind, downstream_id, downstream_name, downstream_instance, by, ended_at, extra)
    VALUES ('connection', r.id, change,
        'component', r.from_component_id, coalesce(up_name, ''), r.from_port,
        'component', r.to_component_id, coalesce(down_name, ''), r.to_port,
        r."by", r.ended_at, jsonb_build_object('kind', r.kind));
    RETURN NULL;
END
$$;

DROP TRIGGER IF EXISTS connection_relationship_history ON public.connection_relationship;
CREATE TRIGGER connection_relationship_history
    AFTER INSERT OR UPDATE OR DELETE ON public.connection_relationship
    FOR EACH ROW EXECUTE FUNCTION public.connection_relationship_history();

-- The relationship view with connections in it, as the catalog implies
-- (TestTheRelationshipViewMatchesTheCatalog). It gains a column, kind, so it is
-- dropped and made again.
DROP VIEW IF EXISTS public.relationship;
CREATE VIEW public.relationship AS
SELECT 'connection'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.from_component_id AS upstream_id,
    r.from_port AS upstream_instance,
    'component'::text AS downstream_kind,
    r.to_component_id AS downstream_id,
    r.to_port AS downstream_instance,
    r.by,
    r.created_at,
    NULL::boolean AS is_primary,
    NULL::uuid AS key_id,
    r.kind,
    NULL::text AS value
  FROM public.connection_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'manages'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    CASE WHEN r.downstream_component_id IS NOT NULL THEN 'component'::text ELSE 'system'::text END AS downstream_kind,
    COALESCE(r.downstream_component_id, r.downstream_system_id) AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    NULL::boolean AS is_primary,
    r.key_id,
    NULL::text AS kind,
    r.value
  FROM public.manages_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'membership'::text AS relationship_type,
    r.id,
    CASE WHEN r.upstream_component_id IS NOT NULL THEN 'component'::text ELSE 'system'::text END AS upstream_kind,
    COALESCE(r.upstream_component_id, r.upstream_system_id) AS upstream_id,
    r.upstream_instance,
    'system'::text AS downstream_kind,
    r.downstream_system_id AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    r.is_primary,
    NULL::uuid AS key_id,
    NULL::text AS kind,
    NULL::text AS value
  FROM public.membership_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'schedules'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    'system'::text AS downstream_kind,
    r.downstream_system_id AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    NULL::boolean AS is_primary,
    r.key_id,
    NULL::text AS kind,
    r.value
  FROM public.schedules_relationship r
  WHERE r.ended_at IS NULL;

-- migrate:down

DROP VIEW IF EXISTS public.relationship;
CREATE VIEW public.relationship AS
SELECT 'manages'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    CASE WHEN r.downstream_component_id IS NOT NULL THEN 'component'::text ELSE 'system'::text END AS downstream_kind,
    COALESCE(r.downstream_component_id, r.downstream_system_id) AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    NULL::boolean AS is_primary,
    r.key_id,
    r.value
  FROM public.manages_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'membership'::text AS relationship_type,
    r.id,
    CASE WHEN r.upstream_component_id IS NOT NULL THEN 'component'::text ELSE 'system'::text END AS upstream_kind,
    COALESCE(r.upstream_component_id, r.upstream_system_id) AS upstream_id,
    r.upstream_instance,
    'system'::text AS downstream_kind,
    r.downstream_system_id AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    r.is_primary,
    NULL::uuid AS key_id,
    NULL::text AS value
  FROM public.membership_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'schedules'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    'system'::text AS downstream_kind,
    r.downstream_system_id AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    NULL::boolean AS is_primary,
    r.key_id,
    r.value
  FROM public.schedules_relationship r
  WHERE r.ended_at IS NULL;

DROP TRIGGER IF EXISTS connection_relationship_history ON public.connection_relationship;
DROP FUNCTION IF EXISTS public.connection_relationship_history();
DELETE FROM public.relationship_history WHERE relationship_type = 'connection';
ALTER TABLE public.connection_relationship DROP COLUMN IF EXISTS by;
