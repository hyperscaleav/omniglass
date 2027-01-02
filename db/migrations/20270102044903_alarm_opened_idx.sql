-- migrate:up

-- The open alarms by when they opened, the later of the raise and the event time
-- (#4578): one raised late for an older event still gets its checks. The sweep asks again, every pass, the
-- reasons of the alarms that opened within a rule's time limit: this finds those few
-- without reading every open alarm, or every alarm ever grouped.
--
-- Upgrade cost: the build reads the whole alarm table, cleared alarms too, and
-- holds back alarm writes, not reads, while it does. Built plainly and not
-- CONCURRENTLY, as every index here is (dbmate's transaction, and no INVALID
-- index left behind on a failed build).
CREATE INDEX IF NOT EXISTS alarm_opened_idx ON public.alarm ((greatest(raised_at, event_at)))
    WHERE cleared_at IS NULL AND promoted_at IS NULL;

-- The planner reads no statistics off a partial index's expression, so without
-- these it guesses a third of the alarms opened in the window, and reads them all.
CREATE STATISTICS IF NOT EXISTS public.alarm_opened_stats ON (greatest(raised_at, event_at)) FROM public.alarm;

-- migrate:down

DROP STATISTICS IF EXISTS public.alarm_opened_stats;
DROP INDEX IF EXISTS public.alarm_opened_idx;
