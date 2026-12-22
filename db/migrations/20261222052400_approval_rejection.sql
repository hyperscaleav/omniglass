-- migrate:up

-- The approvals inbox (#3761, Epic #3624). What waits for an admin is read from
-- what the matching pass already keeps for each record (service_record), so
-- nothing here holds a waiting item. Only a rejection is kept: an admin said no
-- to linking this record to these targets (one, or the candidates of an
-- ambiguous match), so the item stays gone until the match finds something
-- else. It goes with its record.
CREATE TABLE IF NOT EXISTS public.approval_rejection (
    kind text NOT NULL,
    service_id uuid NOT NULL,
    key_id uuid NOT NULL,
    value text NOT NULL,
    target_ids uuid[] NOT NULL,
    rejected_at timestamp with time zone NOT NULL DEFAULT now(),
    -- The record first, so its foreign key's cascade and the matching pass's
    -- delete by record find the row by this key's leading columns.
    PRIMARY KEY (service_id, key_id, value, kind),
    FOREIGN KEY (service_id, key_id, value) REFERENCES public.service_record (service_id, key_id, value) ON DELETE CASCADE,
    CONSTRAINT approval_rejection_kind_check CHECK (kind IN ('ambiguous_match', 'link_move', 're_point'))
);

-- The inbox reads the records with several candidates, and those that share
-- their one candidate with another record, by their outcome.
CREATE INDEX IF NOT EXISTS service_record_waiting_idx ON public.service_record (service_id) WHERE outcome IN ('several', 'shared');

-- migrate:down

DROP INDEX IF EXISTS public.service_record_waiting_idx;
DROP TABLE IF EXISTS public.approval_rejection;
