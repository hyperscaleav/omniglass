-- migrate:up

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

DELETE FROM public.system_health_switch;
