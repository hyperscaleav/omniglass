-- migrate:up

-- The property lane's checks and index (#3820). Both read the whole of property.
-- A check is made valid with writes going on; they wait while the index is built,
-- and reads do not. Built plainly and not CONCURRENTLY, as every index here is
-- (20261028170100_log_retention_indexes.sql): a build that fails leaves nothing
-- behind.
ALTER TABLE public.property VALIDATE CONSTRAINT property_owner_kind_check;
ALTER TABLE public.property VALIDATE CONSTRAINT property_owner_arc_check;
CREATE INDEX IF NOT EXISTS property_record_series_idx ON public.property (record_id, property_type_id, instance, ts DESC, id DESC) WHERE record_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.property_record_series_idx;
