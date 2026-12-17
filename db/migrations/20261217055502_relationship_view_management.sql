-- migrate:up

-- The relationship view with the management type in it (#3633): every
-- relationship type's live rows as one list. It is what the relationship type
-- catalog implies (relationship.ViewSelect), as
-- TestTheRelationshipViewMatchesTheCatalog checks in the database.
CREATE OR REPLACE VIEW public.relationship AS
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

-- migrate:down

CREATE OR REPLACE VIEW public.relationship AS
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
