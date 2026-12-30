-- migrate:up

-- When the outpost took the last complete read that saw the row, by the
-- outpost's own clock (#4242): the time a settled command shows for a value
-- that read found unchanged. last_observed_at stays the read's arrival, which
-- orders reads and judges liveness. Null for a read recorded before this.
ALTER TABLE public.table_instance ADD COLUMN IF NOT EXISTS last_outpost_read_at timestamp with time zone;

-- migrate:down
ALTER TABLE public.table_instance DROP COLUMN IF EXISTS last_outpost_read_at;
