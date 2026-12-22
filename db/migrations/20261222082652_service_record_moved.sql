-- migrate:up

-- The approvals inbox (#3761). The matching pass says, for each record it
-- linked, whether the match now finds a different target than the link it
-- has: a move waits for an admin. Keeping that beside the finding means the
-- inbox reads the records that wait (several candidates, shared, moved) by
-- one partial index, and not every linked record of the fleet.
ALTER TABLE public.service_record ADD COLUMN IF NOT EXISTS moved boolean NOT NULL DEFAULT false;

DROP INDEX IF EXISTS public.service_record_waiting_idx;
CREATE INDEX IF NOT EXISTS service_record_waiting_idx ON public.service_record (service_id) WHERE outcome IN ('several', 'shared') OR moved;

-- migrate:down

DROP INDEX IF EXISTS public.service_record_waiting_idx;
CREATE INDEX IF NOT EXISTS service_record_waiting_idx ON public.service_record (service_id) WHERE outcome IN ('several', 'shared');
ALTER TABLE public.service_record DROP COLUMN IF EXISTS moved;
