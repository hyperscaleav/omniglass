-- migrate:up

-- #3708: a relationship removed before this upgrade left no mark, or one that was
-- checked only once, so a quiet alarm below it could stay quiet for good.
-- Every component with an open alarm that is quiet under a root is marked
-- once, and the next rule sweep checks them: an alarm its root still explains
-- is left as it is.
INSERT INTO public.alarm_root_recheck_due (component_id)
SELECT DISTINCT component_id FROM public.alarm
WHERE cleared_at IS NULL AND promoted_at IS NULL AND root_alarm_id IS NOT NULL AND component_id IS NOT NULL;

-- migrate:down

-- Nothing to undo: the sweep uses the marks up.
