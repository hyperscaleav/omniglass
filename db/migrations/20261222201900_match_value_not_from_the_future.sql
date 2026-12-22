-- migrate:up

-- A value kept before #3889 with a date to come would outrank every reading
-- after it, so it counts from now, as a new one counts from when it arrives
-- (match_value_keep).
UPDATE public.match_value SET seen_ts = now() WHERE seen_ts > now();

-- migrate:down

-- Nothing to undo: the date it had was never true.
