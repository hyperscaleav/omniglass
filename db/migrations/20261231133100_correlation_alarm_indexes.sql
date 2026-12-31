-- migrate:up

-- An index on alarm for the correlation rules (#4197): the preview reads the alarms
-- that cleared in the last days, out of all there ever were.
--
-- Upgrade cost: the build reads the whole alarm table once and holds back alarm
-- writes, not reads, while it does. It stands apart from the new columns so that the
-- lock those take, which holds back reads too, is not kept for the length of the
-- build. With years of alarms, upgrade in a quiet hour.
CREATE INDEX IF NOT EXISTS alarm_cleared_idx ON public.alarm (cleared_at) WHERE cleared_at IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.alarm_cleared_idx;
