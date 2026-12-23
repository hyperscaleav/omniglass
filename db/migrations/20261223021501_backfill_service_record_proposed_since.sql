-- migrate:up

-- A one-time backfill (#3889). Each record the match offered something for
-- before proposed_since was kept gets the time its finding was made, once for
-- each candidate, so a link approved after the upgrade starts when it was
-- proposed. These are the records the match offers something for: one thing fits,
-- or, with no link, several do, or one that a single other record of the service
-- is linked to. A record that shares its one fit with another unlinked one is
-- offered nothing, so it gets no time. Running it twice sets the same times.
UPDATE public.service_record s SET proposed_since = array_fill(s.decided_at, ARRAY[cardinality(s.candidate_ids)])
WHERE s.decided_at IS NOT NULL AND s.proposed_since = '{}' AND cardinality(s.candidate_ids) > 0
  AND (s.outcome = 'matched' OR (s.outcome IN ('several', 'shared')
    AND NOT EXISTS (SELECT 1 FROM public.manages_relationship r
      WHERE r.upstream_component_id = s.service_id AND r.key_id = s.key_id AND r.value = s.value AND r.ended_at IS NULL)
    AND (s.outcome = 'several' OR 1 = (SELECT count(*) FROM public.manages_relationship o
      WHERE o.upstream_component_id = s.service_id AND o.ended_at IS NULL
        AND (o.downstream_component_id = s.candidate_ids[1] OR o.downstream_system_id = s.candidate_ids[1])))));

-- migrate:down

-- Nothing to undo: the column goes with the migration that added it.
SELECT 1;
