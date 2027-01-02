-- migrate:up

-- The open alarms by when they opened (#4578). The sweep asks again, every pass, the
-- reasons of the alarms that opened within a rule's time limit: this finds those few
-- without reading every open alarm, or every alarm ever grouped.
--
-- Upgrade cost: the build reads the whole alarm table, every cleared alarm kept
-- included, though it keeps only the open ones. Alarm writes (raise, clear,
-- promote, move) wait for it; reads do not. Built plainly and not CONCURRENTLY, as
-- every index here is (dbmate's transaction, and no INVALID index left behind on a
-- failed build).
CREATE INDEX IF NOT EXISTS alarm_opened_idx ON public.alarm ((coalesce(event_at, raised_at)))
    WHERE cleared_at IS NULL AND promoted_at IS NULL;

-- The planner reads no statistics off a partial index's expression, so without
-- these it guesses a third of the alarms opened in the window, and reads them all.
CREATE STATISTICS IF NOT EXISTS public.alarm_opened_stats ON (coalesce(event_at, raised_at)) FROM public.alarm;

-- migrate:down

DROP STATISTICS IF EXISTS public.alarm_opened_stats;
DROP INDEX IF EXISTS public.alarm_opened_idx;
