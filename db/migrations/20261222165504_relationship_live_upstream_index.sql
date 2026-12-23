-- migrate:up

-- Deleting a service ends its live links in parts, and each part reads the
-- next live ones in id order (#3820). Keyed on the service and the id, and
-- holding only live rows, the index lets that read stop after the rows it
-- takes, not read every link the service ever had and sort them. Not
-- concurrently, for the reasons 20260813100000_property_system_owner_index.sql
-- gives; the relationship tables are small next to the sample tables.
CREATE INDEX IF NOT EXISTS manages_relationship_live_upstream_idx
    ON public.manages_relationship (upstream_component_id, id)
    WHERE ended_at IS NULL;
CREATE INDEX IF NOT EXISTS schedules_relationship_live_upstream_idx
    ON public.schedules_relationship (upstream_component_id, id)
    WHERE ended_at IS NULL;

-- Whether a row a service holds is one of its records' is asked by the
-- service, the key and the value, of ended relationships as well as live ones
-- (ownRecordInstanceSQL). Manages has this index already
-- (manages_relationship_upstream_record_idx, 20261218172548). Without it on
-- schedules, each such question read every row a booking service schedules.
CREATE INDEX IF NOT EXISTS schedules_relationship_upstream_record_idx
    ON public.schedules_relationship (upstream_component_id, key_id, value);

-- migrate:down

DROP INDEX IF EXISTS public.schedules_relationship_upstream_record_idx;
DROP INDEX IF EXISTS public.schedules_relationship_live_upstream_idx;
DROP INDEX IF EXISTS public.manages_relationship_live_upstream_idx;
