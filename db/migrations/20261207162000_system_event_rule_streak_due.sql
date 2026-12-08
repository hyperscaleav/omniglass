-- migrate:up

-- When a system event rule's pending streak's sustain runs out (#3356,
-- #3249): the evaluation writes it with the streak (the streak's start plus
-- the sustain it holds for, as the rule applies on the system), so the
-- pipeline's tick reads the streaks that have come due from an index instead
-- of joining every pending streak to its rule's bindings each pass, and a
-- hold that expires between samples is evaluated on the tick it comes due. A
-- streak written before this column reads as due (null) and is evaluated
-- once, which writes it.
ALTER TABLE public.system_event_rule_state ADD COLUMN IF NOT EXISTS due_at timestamptz;
CREATE INDEX IF NOT EXISTS system_event_rule_state_due_idx ON public.system_event_rule_state (due_at);

-- migrate:down

DROP INDEX IF EXISTS public.system_event_rule_state_due_idx;
ALTER TABLE public.system_event_rule_state DROP COLUMN IF EXISTS due_at;
