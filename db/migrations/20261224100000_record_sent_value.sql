-- migrate:up

-- Whether a record has sent a value (#3820). A record that sent one waits for the
-- record retention, so the sweep each landing runs reads only the ones that sent
-- none, the only ones it can let go of after the unmatched list's age. The index
-- holds just those.
ALTER TABLE public.service_record ADD COLUMN IF NOT EXISTS sent_value boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS service_record_unsent_heard_idx ON public.service_record (service_id, heard_at) WHERE NOT sent_value;

-- migrate:down

DROP INDEX IF EXISTS public.service_record_unsent_heard_idx;
ALTER TABLE public.service_record DROP COLUMN IF EXISTS sent_value;
