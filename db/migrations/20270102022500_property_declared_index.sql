-- migrate:up
-- #4549: every rule reads a property's value set by hand first, so each read
-- of a property asks for the newest declared row on the owner's instance ''.
-- property_series_idx carries no provenance, and a series holds far more
-- observations than edits; these answer the read with one probe, and cost an
-- insert only a hand-set row pays.
--
-- Deliberately NOT concurrently, for the reasons
-- 20260813100000_property_system_owner_index.sql gives.
CREATE INDEX IF NOT EXISTS property_declared_idx
    ON public.property USING btree (component_id, property_type_id, id DESC)
    WHERE (component_id IS NOT NULL AND provenance = 'declared' AND instance = '');
CREATE INDEX IF NOT EXISTS property_system_declared_idx
    ON public.property USING btree (system_id, property_type_id, id DESC)
    WHERE (system_id IS NOT NULL AND provenance = 'declared' AND instance = '');

-- migrate:down
DROP INDEX IF EXISTS public.property_system_declared_idx;
DROP INDEX IF EXISTS public.property_declared_idx;
