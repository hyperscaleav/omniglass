-- migrate:up
-- #2887 (ADR-2877 points 4 and 7): a table row's lifecycle. A row is live
-- while the latest complete read of its table saw it; one complete read
-- without it makes it missing since that read's time (missing_since), its
-- last observed time the read before; it ends (ended_at, with end_reason)
-- when its table's expiry passes after it was last observed (expired), when
-- an operator ends it early (operator), or when its driver stops reading the
-- table (table_gone). A row that returns, missing or ended, is live again:
-- the same row, both columns cleared. Deleting the endpoint still removes
-- its tables and their rows (the cascade the table read was made with).
--
-- A read that failed, faulted or was capped changes no row: it marks the
-- table stale (table_read.stale_since, the first such read since the
-- table's latest complete read), which the next complete read clears.
-- #2608's no-data design has built no staleness to reuse, so the table
-- carries its own.
ALTER TABLE public.table_instance ADD COLUMN IF NOT EXISTS missing_since timestamp with time zone;
ALTER TABLE public.table_instance ADD COLUMN IF NOT EXISTS ended_at timestamp with time zone;
ALTER TABLE public.table_instance ADD COLUMN IF NOT EXISTS end_reason text;
ALTER TABLE public.table_read ADD COLUMN IF NOT EXISTS stale_since timestamp with time zone;

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'table_instance_end_reason_check') THEN
    ALTER TABLE public.table_instance ADD CONSTRAINT table_instance_end_reason_check
      CHECK (end_reason IN ('expired', 'operator', 'table_gone'));
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'table_instance_ended_check') THEN
    ALTER TABLE public.table_instance ADD CONSTRAINT table_instance_ended_check
      CHECK ((ended_at IS NULL) = (end_reason IS NULL));
  END IF;
END $$;

-- The expiry sweep walks the rows still missing; retention walks the ended.
CREATE INDEX IF NOT EXISTS table_instance_missing_idx
    ON public.table_instance USING btree (missing_since)
    WHERE missing_since IS NOT NULL AND ended_at IS NULL;
CREATE INDEX IF NOT EXISTS table_instance_ended_idx
    ON public.table_instance USING btree (ended_at)
    WHERE ended_at IS NOT NULL;

-- migrate:down
DROP INDEX IF EXISTS public.table_instance_ended_idx;
DROP INDEX IF EXISTS public.table_instance_missing_idx;
ALTER TABLE public.table_instance DROP CONSTRAINT IF EXISTS table_instance_ended_check;
ALTER TABLE public.table_instance DROP CONSTRAINT IF EXISTS table_instance_end_reason_check;
ALTER TABLE public.table_read DROP COLUMN IF EXISTS stale_since;
ALTER TABLE public.table_instance DROP COLUMN IF EXISTS end_reason;
ALTER TABLE public.table_instance DROP COLUMN IF EXISTS ended_at;
ALTER TABLE public.table_instance DROP COLUMN IF EXISTS missing_since;
