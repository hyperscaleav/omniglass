-- migrate:up

-- Two indexes on alarm for the correlation rules (#4197).
--
-- Counting what an operator's rules hold under a root reads those alarms alone, not
-- the thousands a shipped rule may have put there. The preview reads the alarms that
-- cleared in the last days, out of all there ever were.
--
-- Upgrade cost: each build reads the whole alarm table once and holds back alarm
-- writes, not reads, while it does. They stand apart from the new columns so that the
-- lock those take, which holds back reads too, is not kept for the length of the
-- builds. With years of alarms, upgrade in a quiet hour.
CREATE INDEX IF NOT EXISTS alarm_root_own_idx ON public.alarm (root_alarm_id)
    WHERE correlation_own AND cleared_at IS NULL AND promoted_at IS NULL;
CREATE INDEX IF NOT EXISTS alarm_cleared_idx ON public.alarm (cleared_at) WHERE cleared_at IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.alarm_cleared_idx;
DROP INDEX IF EXISTS public.alarm_root_own_idx;
