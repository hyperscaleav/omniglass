-- migrate:up

-- A one-time backfill (#3761). Each record the match found one target for,
-- whose live link leads somewhere else, is marked moved, so the approvals
-- inbox lists it without waiting for the next matching pass. Running it twice
-- sets the same marks.
UPDATE public.service_record s SET moved = true
WHERE s.outcome = 'matched' AND NOT s.moved AND EXISTS (
    SELECT 1 FROM public.manages_relationship r
    WHERE r.upstream_component_id = s.service_id AND r.key_id = s.key_id AND r.value = s.value AND r.ended_at IS NULL
      AND COALESCE(r.downstream_component_id, r.downstream_system_id) <> s.candidate_ids[1]);

-- migrate:down

-- Nothing to undo: the matching pass sets the mark again for what it finds.
SELECT 1;
