-- migrate:up

-- The relationship view (#3632, Epic #3624): every relationship type's live
-- rows as one list, each end as its kind and id, and each type's extra
-- columns as nullable columns. It is what the relationship type catalog
-- implies (relationship.ViewSelect): TestTheRelationshipViewMatchesTheCatalog
-- compares the two in the database, so a catalog change that moves the view
-- fails until a new migration writes it again (never an edit of this one).
-- Hot paths read each type's own table, never this view.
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

-- migrate:down

DROP VIEW IF EXISTS public.relationship;
