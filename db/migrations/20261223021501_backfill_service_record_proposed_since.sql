-- migrate:up transaction:false

-- A one-time backfill (#3889). Each record the match offered something for
-- before proposed_since was kept gets the time its finding was made, once for
-- each candidate, so a link approved after the upgrade starts when it was
-- proposed. These are the records the match offers something for: one thing fits,
-- or, with no link, several do, or one that a single other record of the service
-- is linked to. A record that shares its one fit with another unlinked one is
-- offered nothing, so it gets no time. Running it twice sets the same times.
--
-- It rewrites most of the table, so it commits every 1,000 records. The chart
-- stops the old server before it migrates, and the lab migrates before its server
-- starts, but nothing stops a migrate run by hand while an old server still takes
-- telemetry. A landing then waits for one batch at most. A run cut short picks up
-- where it stopped: a record with its times already is left alone.
-- transaction:false is what lets a batch commit, and it needs this one statement
-- to be the whole migration.
DO $$
DECLARE
    last_service uuid := '00000000-0000-0000-0000-000000000000';
    last_key uuid := '00000000-0000-0000-0000-000000000000';
    last_value text := '';
BEGIN
    LOOP
        WITH batch AS MATERIALIZED (
            SELECT service_id, key_id, value FROM public.service_record
            WHERE (service_id, key_id, value) > (last_service, last_key, last_value)
            ORDER BY service_id, key_id, value LIMIT 1000
        ), filled AS (
            UPDATE public.service_record s SET proposed_since = array_fill(s.decided_at, ARRAY[cardinality(s.candidate_ids)])
            FROM batch b
            WHERE s.service_id = b.service_id AND s.key_id = b.key_id AND s.value = b.value
              AND s.decided_at IS NOT NULL AND s.proposed_since = '{}' AND cardinality(s.candidate_ids) > 0
              AND (s.outcome = 'matched' OR (s.outcome IN ('several', 'shared')
                AND NOT EXISTS (SELECT 1 FROM public.manages_relationship r
                  WHERE r.upstream_component_id = s.service_id AND r.key_id = s.key_id AND r.value = s.value AND r.ended_at IS NULL)
                AND (s.outcome = 'several' OR 1 = (SELECT count(*) FROM public.manages_relationship o
                  WHERE o.upstream_component_id = s.service_id AND o.ended_at IS NULL
                    AND (o.downstream_component_id = s.candidate_ids[1] OR o.downstream_system_id = s.candidate_ids[1])))))
        )
        SELECT service_id, key_id, value INTO last_service, last_key, last_value
        FROM batch ORDER BY service_id DESC, key_id DESC, value DESC LIMIT 1;
        EXIT WHEN NOT FOUND;
        COMMIT;
    END LOOP;
END $$;

-- migrate:down

-- Nothing to undo: the column goes with the migration that added it.
SELECT 1;
