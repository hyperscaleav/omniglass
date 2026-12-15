-- migrate:up

-- #3656: a one-time data step for an install upgraded from health worked out
-- from slots. It keeps that health until the two shipped slot rules have run
-- on every system a slot can move: the switch row is written in mode
-- 'slots', and each such system (one with a slot whose impact is not none)
-- is marked due, durably. A server flips the row once those marks drain. An
-- install with no system yet starts switched.
INSERT INTO public.system_health_switch (mode)
SELECT CASE WHEN EXISTS (SELECT 1 FROM public.system) THEN 'slots' ELSE 'alarms' END
ON CONFLICT (id) DO NOTHING;

INSERT INTO public.system_event_rule_due (system_id)
SELECT DISTINCT s.id FROM public.system s
JOIN public.system_slot r ON r.impact <> 'none'
  AND ((r.owner_kind = 'standard' AND r.standard_id = s.standard_id) OR (r.owner_kind = 'system' AND r.system_id = s.id))
ON CONFLICT (system_id) DO NOTHING;

-- migrate:down

DELETE FROM public.system_health_switch;
