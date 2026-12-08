-- migrate:up

-- #3357: the evaluator's own clear writes no audit row, which used to carry the
-- reason an alarm cleared (an instance that expired, an endpoint deleted, a
-- rule that no longer evaluates it). The alarm row keeps it now. Nullable with
-- no default, so the add rewrites nothing; NULL on every alarm cleared before
-- this (their audit rows keep their reasons), on an open alarm, and on a clear
-- with no cause or a person's, whose audit row names them.
ALTER TABLE public.alarm
    ADD COLUMN IF NOT EXISTS cleared_reason text;

-- migrate:down

ALTER TABLE public.alarm
    DROP COLUMN IF EXISTS cleared_reason;
