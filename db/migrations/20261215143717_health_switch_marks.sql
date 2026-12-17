-- migrate:up

-- Whether the mark was made by a write that took something away or changed what
-- a rule asks (a component left its slot, an override was withdrawn, a rule was
-- edited). No reading carries the time of such a write, so an alarm it causes
-- opens no earlier than the mark (#3697).
ALTER TABLE public.system_event_rule_due ADD COLUMN IF NOT EXISTS by_change boolean NOT NULL DEFAULT false;

-- When the newest such write on a system was, kept once its mark is spent: a
-- rule with a sustain opens its alarm some time after.
CREATE TABLE IF NOT EXISTS public.system_event_rule_change (
    system_id uuid PRIMARY KEY REFERENCES public.system(id) ON DELETE CASCADE,
    changed_at timestamp with time zone NOT NULL
);

-- #3697: a one-time data step for an install upgraded from health worked out
-- from slots. Every system keeps the health it had until the three shipped
-- rules have run on it: the switch row is written in mode 'slots', and every
-- system is marked due, durably. A server flips the row once those marks
-- drain. An install with no system yet starts switched.
INSERT INTO public.system_health_switch (mode)
SELECT CASE WHEN EXISTS (SELECT 1 FROM public.system) THEN 'slots' ELSE 'alarms' END
ON CONFLICT (id) DO NOTHING;

INSERT INTO public.system_event_rule_due (system_id) SELECT id FROM public.system;

-- migrate:down

DROP TABLE IF EXISTS public.system_event_rule_change;
ALTER TABLE public.system_event_rule_due DROP COLUMN IF EXISTS by_change;

DELETE FROM public.system_health_switch;
