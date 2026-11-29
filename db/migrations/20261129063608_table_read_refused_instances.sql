-- migrate:up
-- #2887 (ADR-2877 point 7): a component holds at most 4,096 instances of a
-- key, live and missing together; past it a complete read's new rows are
-- refused and counted, the rows it holds landing. refused_instances is how
-- many its table's latest complete read refused, and refused_digest which
-- (a digest of their names, empty for none), so the fault naming the cap is
-- told when the refusal changes, not on every read (as an outpost tells its
-- faults transition-only).
ALTER TABLE public.table_read ADD COLUMN IF NOT EXISTS refused_instances integer DEFAULT 0 NOT NULL;
ALTER TABLE public.table_read ADD COLUMN IF NOT EXISTS refused_digest text DEFAULT '' NOT NULL;

-- migrate:down
ALTER TABLE public.table_read DROP COLUMN IF EXISTS refused_digest;
ALTER TABLE public.table_read DROP COLUMN IF EXISTS refused_instances;
