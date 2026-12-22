-- migrate:up

-- #3730 (ADR-3730): the API and the console say an alarm is "caused" by its
-- root. A held-back notification stores why in last_error, and the server
-- reads that exact sentence to name the root alarm, so the rows an earlier
-- release wrote must say the new sentence too. Only a row that holds the old
-- sentence exactly is changed, so it is safe to run twice.
UPDATE public.notification
SET last_error = 'caused by an upstream outage: its root alarm notifies for it'
WHERE last_error = 'a consequence of an upstream outage: its root alarm notifies for it';

-- migrate:down

UPDATE public.notification
SET last_error = 'a consequence of an upstream outage: its root alarm notifies for it'
WHERE last_error = 'caused by an upstream outage: its root alarm notifies for it';
