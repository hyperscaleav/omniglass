-- migrate:up

-- When an evaluation's inputs were captured and when they last changed
-- (#3363, #3249). An evaluated state row carries the time of its newest input
-- sample (inputs_captured_at) and the time an input last moved
-- (inputs_changed_at) beside computed_at, written in the statement that writes
-- the row. A skipped evaluation writes no row, so freshness is proved by the
-- partition's last pass instead. A row written before these columns reads null.
ALTER TABLE public.component_calc_rule_state ADD COLUMN IF NOT EXISTS inputs_captured_at timestamptz;
ALTER TABLE public.component_calc_rule_state ADD COLUMN IF NOT EXISTS inputs_changed_at timestamptz;
ALTER TABLE public.system_calc_rule_state ADD COLUMN IF NOT EXISTS inputs_captured_at timestamptz;
ALTER TABLE public.system_calc_rule_state ADD COLUMN IF NOT EXISTS inputs_changed_at timestamptz;
ALTER TABLE public.component_event_rule_state ADD COLUMN IF NOT EXISTS inputs_captured_at timestamptz;
ALTER TABLE public.component_event_rule_state ADD COLUMN IF NOT EXISTS inputs_changed_at timestamptz;
ALTER TABLE public.system_event_rule_state ADD COLUMN IF NOT EXISTS inputs_captured_at timestamptz;
ALTER TABLE public.system_event_rule_state ADD COLUMN IF NOT EXISTS inputs_changed_at timestamptz;

-- The last pass a holder made over a partition (#3363): one row per partition,
-- stamped by the server clock at most once an interval (the coalesced live
-- stamp), advancing on a pass that only skipped. Pass lag is now minus
-- passed_at. Derived state: it carries no history.
CREATE TABLE IF NOT EXISTS public.evaluation_partition_pass (
    partition integer PRIMARY KEY CHECK (partition >= 0),
    passed_at timestamptz NOT NULL
);

-- The oldest unspent due mark of a kind is the head of an index on its time.
CREATE INDEX IF NOT EXISTS component_calc_rule_pending_marked_idx ON public.component_calc_rule_pending (marked_at);
CREATE INDEX IF NOT EXISTS component_event_due_marked_idx ON public.component_event_due (marked_at);
CREATE INDEX IF NOT EXISTS system_event_rule_due_marked_idx ON public.system_event_rule_due (marked_at);

-- migrate:down

DROP INDEX IF EXISTS public.system_event_rule_due_marked_idx;
DROP INDEX IF EXISTS public.component_event_due_marked_idx;
DROP INDEX IF EXISTS public.component_calc_rule_pending_marked_idx;
DROP TABLE IF EXISTS public.evaluation_partition_pass;
ALTER TABLE public.system_event_rule_state DROP COLUMN IF EXISTS inputs_changed_at;
ALTER TABLE public.system_event_rule_state DROP COLUMN IF EXISTS inputs_captured_at;
ALTER TABLE public.component_event_rule_state DROP COLUMN IF EXISTS inputs_changed_at;
ALTER TABLE public.component_event_rule_state DROP COLUMN IF EXISTS inputs_captured_at;
ALTER TABLE public.system_calc_rule_state DROP COLUMN IF EXISTS inputs_changed_at;
ALTER TABLE public.system_calc_rule_state DROP COLUMN IF EXISTS inputs_captured_at;
ALTER TABLE public.component_calc_rule_state DROP COLUMN IF EXISTS inputs_changed_at;
ALTER TABLE public.component_calc_rule_state DROP COLUMN IF EXISTS inputs_captured_at;
