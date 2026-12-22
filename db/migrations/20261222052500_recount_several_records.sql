-- migrate:up

-- A one-time backfill (#3761, Epic #3624). Before this release a lookup
-- stopped at three candidates, so a record the match found several things for
-- keeps at most three and says it found two. The approvals inbox would offer
-- those three as if they were all. Each such record is marked due, so the
-- next matching pass counts it again under the new limit and keeps what it
-- finds. Running it twice only marks them again: the pass takes each mark and
-- deletes it.
INSERT INTO public.match_due (service_id, key_id, value)
SELECT service_id, key_id, value FROM public.service_record WHERE outcome = 'several';

-- migrate:down

-- Nothing to undo: the marks are work the matching pass takes and deletes.
SELECT 1;
