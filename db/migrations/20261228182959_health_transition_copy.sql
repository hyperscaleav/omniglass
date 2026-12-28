-- migrate:up

-- #4170: a one-time copy of every health row property holds, a location's
-- included, into the table that keeps them, exactly as each was stored. They go in
-- the order they were written (property.id), so each owner's rows keep theirs, and
-- the next change to an owner is numbered above them.
--
-- It is one statement, so a run cut short leaves nothing half copied. It takes no
-- lock a read or a write of property waits on. A server of the old version must be
-- stopped before it, as the chart does: a change such a server wrote afterwards
-- would be in property alone.
--
-- It copies only into an empty table, so running it again adds nothing.
INSERT INTO public.health_transition (ts, owner_kind, component_id, system_id, location_id, value, cause, root_alarm_id)
SELECT p.ts, p.owner_kind, p.component_id, p.system_id, p.location_id, p.value #>> '{}', p.cause, p.root_alarm_id
FROM public.property p
WHERE p.property_type_id = (SELECT t.id FROM public.property_type t WHERE t.namespace = 'builtin' AND t.name = 'health')
  AND p.owner_kind = ANY (ARRAY['component'::text, 'system'::text, 'location'::text])
  AND p.instance = '' AND p.provenance = 'calculated'
  AND NOT EXISTS (SELECT 1 FROM public.health_transition)
ORDER BY p.id;

-- migrate:down

-- Nothing to undo: the rows go with the table. property still holds the ones its
-- retention has not deleted since; anything older is lost with the table.
SELECT 1;
