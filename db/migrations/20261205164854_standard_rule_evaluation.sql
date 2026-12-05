-- migrate:up

-- #3207 (epic #3200, ADR-3200): a standard rule is evaluated on a member's
-- sample of a key it reads and on a membership change, never by a fleet
-- sweep. The write that could move a system's rules marks the system due
-- here (one row per system, so however many samples land between two sweep
-- ticks the system is evaluated once); the rule sweep evaluates each marked system
-- in a transaction of its own.
CREATE TABLE IF NOT EXISTS public.standard_rule_due (
    system_id uuid NOT NULL PRIMARY KEY REFERENCES public.system(id) ON DELETE CASCADE,
    marked_at timestamp with time zone NOT NULL DEFAULT now()
);

-- A rule's pending streak on one binding of one system (its member per read
-- slot, the alarm's identity), so a sustain survives a restart, as
-- event_rule_state does for an event rule.
CREATE TABLE IF NOT EXISTS public.standard_rule_state (
    rule_id uuid NOT NULL REFERENCES public.standard_rule(id) ON DELETE CASCADE,
    system_id uuid NOT NULL REFERENCES public.system(id) ON DELETE CASCADE,
    identity text NOT NULL,
    pending text NOT NULL CHECK (pending IN ('fire', 'clear')),
    since timestamp with time zone NOT NULL,
    PRIMARY KEY (rule_id, system_id, identity)
);

CREATE INDEX IF NOT EXISTS standard_rule_state_system_idx ON public.standard_rule_state (system_id);

-- The open alarms of a rule, by rule, for a rule's change or deletion.
CREATE INDEX IF NOT EXISTS alarm_standard_rule_open_idx ON public.alarm (standard_rule_id) WHERE cleared_at IS NULL AND standard_rule_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.alarm_standard_rule_open_idx;
DROP TABLE IF EXISTS public.standard_rule_state;
DROP TABLE IF EXISTS public.standard_rule_due;
