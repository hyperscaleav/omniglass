-- migrate:up

-- Every component's and system's page asks which records propose it (#4036).
-- This finds them by what they propose, so the page reads its own few and not
-- every record that waits. It covers the same rows as service_record_waiting_idx.
-- fastupdate is off: with it on, new rows sit in a list that every read goes through.
CREATE INDEX IF NOT EXISTS service_record_proposes_idx ON public.service_record USING gin (candidate_ids) WITH (fastupdate = off) WHERE outcome IN ('several', 'shared') OR moved OR first_match;

-- migrate:down

DROP INDEX IF EXISTS public.service_record_proposes_idx;
