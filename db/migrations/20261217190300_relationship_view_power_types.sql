-- migrate:up

-- The relationship view with power, connection, host and signal in it, and
-- what a signal carries (#3634): every relationship type's live rows as one
-- list. It is what the relationship type catalog implies
-- (relationship.ViewSelect), as TestTheRelationshipViewMatchesTheCatalog checks
-- in the database. A replace can only add columns at the end, and carries sorts
-- first, so the view is dropped and made again.
DROP VIEW IF EXISTS public.relationship;
CREATE VIEW public.relationship AS
SELECT 'connection'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    'component'::text AS downstream_kind,
    r.downstream_component_id AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    NULL::text AS carries,
    NULL::uuid AS key_id,
    NULL::text AS value
  FROM public.connection_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'host'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    'component'::text AS downstream_kind,
    r.downstream_component_id AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    NULL::text AS carries,
    NULL::uuid AS key_id,
    NULL::text AS value
  FROM public.host_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'management'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    'component'::text AS downstream_kind,
    r.downstream_component_id AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    NULL::text AS carries,
    r.key_id,
    r.value
  FROM public.management_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'observation'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    CASE WHEN r.downstream_component_id IS NOT NULL THEN 'component'::text ELSE 'system'::text END AS downstream_kind,
    COALESCE(r.downstream_component_id, r.downstream_system_id) AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    NULL::text AS carries,
    r.key_id,
    r.value
  FROM public.observation_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'power'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    'component'::text AS downstream_kind,
    r.downstream_component_id AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    NULL::text AS carries,
    NULL::uuid AS key_id,
    NULL::text AS value
  FROM public.power_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'signal'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    'component'::text AS downstream_kind,
    r.downstream_component_id AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    r.carries,
    NULL::uuid AS key_id,
    NULL::text AS value
  FROM public.signal_relationship r
  WHERE r.ended_at IS NULL;

-- migrate:down

DROP VIEW IF EXISTS public.relationship;
CREATE VIEW public.relationship AS
SELECT 'management'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    'component'::text AS downstream_kind,
    r.downstream_component_id AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    r.key_id,
    r.value
  FROM public.management_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'observation'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    CASE WHEN r.downstream_component_id IS NOT NULL THEN 'component'::text ELSE 'system'::text END AS downstream_kind,
    COALESCE(r.downstream_component_id, r.downstream_system_id) AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    r.key_id,
    r.value
  FROM public.observation_relationship r
  WHERE r.ended_at IS NULL;
