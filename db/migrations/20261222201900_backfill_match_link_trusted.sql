-- migrate:up

-- The links a match made before #3889 (ADR-3889.2) keep what they did, with
-- one gate: a link that stands on a value a person typed, whose typist was
-- never recorded, carries a command only for someone who may also command the
-- component that manages. So a link is trusted here only when the thing it
-- leads to reports, itself, a value the record says on a compared field: the
-- test commands used until now. Every other link a match made keeps the
-- default, not trusted, until the pass finds it again on the thing's own
-- word.
UPDATE public.manages_match m SET trusted = true
FROM public.manages_relationship r
WHERE r.id = m.relationship_id AND NOT m.trusted
  AND EXISTS (SELECT 1 FROM public.service_record_field f
    JOIN public.match_value v ON v.key_id = f.field_key_id AND v.value = f.said_value
    WHERE f.service_id = r.upstream_component_id AND f.key_id = r.key_id AND f.value = r.value AND f.compared
      AND v.owner_id = coalesce(r.downstream_component_id, r.downstream_system_id) AND NOT v.declared);

-- migrate:down

-- Nothing to undo: the column goes with the migration before this one.
