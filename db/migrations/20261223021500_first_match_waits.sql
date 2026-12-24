-- migrate:up

-- A match proposes and never links (#3889). A record's first match (it fits one
-- component or system, and has no link) waits for someone to approve it. It
-- sits beside moved, so Approvals reads every record that waits by one partial
-- index.
ALTER TABLE public.service_record ADD COLUMN IF NOT EXISTS first_match boolean NOT NULL DEFAULT false;

-- Since when the match has proposed each of candidate_ids, in its order, empty
-- while it proposes nothing. An approved link starts from then, not from the
-- approval.
ALTER TABLE public.service_record ADD COLUMN IF NOT EXISTS proposed_since timestamp with time zone[] NOT NULL DEFAULT '{}';

DROP INDEX IF EXISTS public.service_record_waiting_idx;
CREATE INDEX IF NOT EXISTS service_record_waiting_idx ON public.service_record (service_id) WHERE outcome IN ('several', 'shared') OR moved OR first_match;

ALTER TABLE public.approval_rejection DROP CONSTRAINT IF EXISTS approval_rejection_kind_check;
ALTER TABLE public.approval_rejection ADD CONSTRAINT approval_rejection_kind_check CHECK (kind IN ('first_match', 'ambiguous_match', 'link_move', 're_point'));

-- The links an older match made stay, with the line that made each. What each
-- one was proven by is not read any more: nothing checks a link again.
ALTER TABLE public.manages_match DROP COLUMN IF EXISTS proof_relationship_id;

-- migrate:down

ALTER TABLE public.manages_match ADD COLUMN IF NOT EXISTS proof_relationship_id uuid;
DELETE FROM public.approval_rejection WHERE kind = 'first_match';
ALTER TABLE public.approval_rejection DROP CONSTRAINT IF EXISTS approval_rejection_kind_check;
ALTER TABLE public.approval_rejection ADD CONSTRAINT approval_rejection_kind_check CHECK (kind IN ('ambiguous_match', 'link_move', 're_point'));
DROP INDEX IF EXISTS public.service_record_waiting_idx;
CREATE INDEX IF NOT EXISTS service_record_waiting_idx ON public.service_record (service_id) WHERE outcome IN ('several', 'shared') OR moved;
ALTER TABLE public.service_record DROP COLUMN IF EXISTS proposed_since;
ALTER TABLE public.service_record DROP COLUMN IF EXISTS first_match;
