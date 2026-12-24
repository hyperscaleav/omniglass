-- migrate:up

-- A one-time backfill (#4038). Before this release a record's own ID counted
-- when it came through another platform's link, so a room record could be
-- proposed for a room only another platform calls by that ID. The new rule
-- marks nothing due by itself, so a proposal or a count made under the old
-- rule would stay. Each record the match found something for is marked due,
-- so the next matching pass judges it again under the new rule. A record that
-- found nothing (none, no_field) cannot gain a match from a narrower rule, so
-- it is left alone. Running it twice only marks them again: the pass takes
-- each mark and deletes it.
INSERT INTO public.match_due (service_id, key_id, value)
SELECT service_id, key_id, value FROM public.service_record WHERE outcome NOT IN ('none', 'no_field');

-- migrate:down

-- Nothing to undo: the marks are work the matching pass takes and deletes.
SELECT 1;
