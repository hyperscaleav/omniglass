-- migrate:up

-- #3708: a mark in alarm_root_recheck_due is checked twice. A transaction that was
-- open when a relationship was removed may have read it first, and commit a
-- quiet alarm after the first check. recheck_after is set at the first check:
-- the second runs once every transaction older than it has ended, and the mark
-- goes then. The sweep reads the whole table, so nothing used the index.
ALTER TABLE public.alarm_root_recheck_due ADD COLUMN IF NOT EXISTS recheck_after xid8;

DROP INDEX IF EXISTS public.alarm_root_recheck_due_component_idx;

-- migrate:down

CREATE INDEX IF NOT EXISTS alarm_root_recheck_due_component_idx ON public.alarm_root_recheck_due (component_id);
ALTER TABLE public.alarm_root_recheck_due DROP COLUMN IF EXISTS recheck_after;
