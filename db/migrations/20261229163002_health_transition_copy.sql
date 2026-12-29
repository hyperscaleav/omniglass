-- migrate:up

-- #4170: a one-time copy of every health row property holds, a location's
-- included, into the table that keeps them, exactly as each was stored. They go in
-- the order they were written (property.id), so each owner's rows keep theirs, and
-- the next change to an owner is numbered above them.
--
-- The whole file is one transaction, so a run cut short leaves nothing half copied.
-- The copy takes no lock a read or a write of property waits on. The foreign keys
-- come after it, each checked once over the whole table: with them in place first,
-- Postgres remembers every row it has to check, 84 MB for 2 million of them, and
-- the copy takes two to three times as long. While a key is added, nothing can be
-- written to the owner's table.
--
-- A server of the old version must be stopped before it, as the chart does: a
-- change such a server wrote afterwards would be in property alone.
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

-- One index an owner kind, in the order the rows were written: an owner's newest
-- row, the rows that go when it is deleted, and a stretch of time, which is found by
-- walking back from the newest row, so ts is in the index too.
CREATE INDEX IF NOT EXISTS health_transition_component_idx ON public.health_transition (component_id, id) INCLUDE (ts) WHERE component_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS health_transition_system_idx ON public.health_transition (system_id, id) INCLUDE (ts) WHERE system_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS health_transition_location_idx ON public.health_transition (location_id, id) INCLUDE (ts) WHERE location_id IS NOT NULL;

ALTER TABLE public.health_transition DROP CONSTRAINT IF EXISTS health_transition_component_id_fkey;
ALTER TABLE public.health_transition ADD CONSTRAINT health_transition_component_id_fkey FOREIGN KEY (component_id) REFERENCES public.component(id) ON DELETE CASCADE;
ALTER TABLE public.health_transition DROP CONSTRAINT IF EXISTS health_transition_system_id_fkey;
ALTER TABLE public.health_transition ADD CONSTRAINT health_transition_system_id_fkey FOREIGN KEY (system_id) REFERENCES public.system(id) ON DELETE CASCADE;
ALTER TABLE public.health_transition DROP CONSTRAINT IF EXISTS health_transition_location_id_fkey;
ALTER TABLE public.health_transition ADD CONSTRAINT health_transition_location_id_fkey FOREIGN KEY (location_id) REFERENCES public.location(id) ON DELETE CASCADE;

-- migrate:down

-- Nothing to undo: the rows go with the table. property still holds the ones its
-- retention has not deleted since; anything older is lost with the table.
SELECT 1;
