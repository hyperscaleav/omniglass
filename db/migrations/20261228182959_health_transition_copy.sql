-- migrate:up

-- #4170: a one-time copy of every health row property holds, a location's
-- included, into the table that keeps them. They go in the order they were
-- written (property.id), so each owner's rows keep theirs. Where the server's
-- clock had stepped back and left a row earlier than one before it, the row takes
-- the latest time its owner had reached. The log says how many did.
--
-- It is one statement: the two sorts it needs spill to disk, so its memory does
-- not grow with the history, and a run cut short leaves nothing half copied. It
-- takes no lock a read or a write of property waits on. A server of the old
-- version must be stopped before it, as the chart does: a change such a server
-- wrote afterwards would be in property alone.
--
-- It copies only into an empty table, so running it again adds nothing.
DO $$
DECLARE
    copied bigint;
    moved bigint;
BEGIN
    IF EXISTS (SELECT 1 FROM public.health_transition) THEN
        RETURN;
    END IF;
    WITH old AS MATERIALIZED (
        SELECT p.id, p.ts, p.owner_kind, p.component_id, p.system_id, p.location_id,
               p.value #>> '{}' AS value, p.cause, p.root_alarm_id,
               max(p.ts) OVER (PARTITION BY p.owner_kind, coalesce(p.component_id, p.system_id, p.location_id)
                               ORDER BY p.id ROWS UNBOUNDED PRECEDING) AS reached
        FROM public.property p
        WHERE p.property_type_id = (SELECT t.id FROM public.property_type t WHERE t.namespace = 'builtin' AND t.name = 'health')
          AND p.owner_kind = ANY (ARRAY['component'::text, 'system'::text, 'location'::text])
          AND p.instance = '' AND p.provenance = 'calculated'
    ), put AS (
        INSERT INTO public.health_transition (ts, owner_kind, component_id, system_id, location_id, value, cause, root_alarm_id)
        SELECT reached, owner_kind, component_id, system_id, location_id, value, cause, root_alarm_id
        FROM old ORDER BY id
    )
    SELECT count(*), count(*) FILTER (WHERE reached > ts) INTO copied, moved FROM old;
    IF copied > 0 THEN
        RAISE LOG 'health_transition: copied % health rows; % were earlier than the row before them and took its time', copied, moved;
    END IF;
END $$;

-- migrate:down

-- Nothing to undo: the rows go with the table, and property still holds its own.
SELECT 1;
