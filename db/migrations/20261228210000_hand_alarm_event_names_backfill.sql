-- migrate:up

-- One-time data backfill (#4196): alarm-raised and alarm-cleared become the
-- events only a person's own raise and clear of an alarm write. Before this
-- they were ordinary names, so an operator could have made a type of either name
-- and an event rule that writes it. Such a rule would be refused its event, and
-- open no alarm, so it is pointed at the platform's own rule-fired and
-- rule-cleared. The events it wrote before keep their type: history stays as it
-- was. Idempotent: a second run finds nothing.
DO $$
DECLARE
    fired uuid := (SELECT id FROM public.event_type WHERE namespace = 'builtin' AND name = 'rule-fired');
    cleared uuid := (SELECT id FROM public.event_type WHERE namespace = 'builtin' AND name = 'rule-cleared');
BEGIN
    -- A fresh database has no types yet, and no rules.
    IF fired IS NULL OR cleared IS NULL THEN
        RETURN;
    END IF;
    UPDATE public.component_event_rule SET fire_event_type_id = fired
     WHERE fire_event_type_id IN (SELECT id FROM public.event_type WHERE lower(name) IN ('alarm-raised', 'alarm-cleared'));
    UPDATE public.component_event_rule SET clear_event_type_id = cleared
     WHERE clear_event_type_id IN (SELECT id FROM public.event_type WHERE lower(name) IN ('alarm-raised', 'alarm-cleared'));
    UPDATE public.system_event_rule SET fire_event_type_id = fired
     WHERE fire_event_type_id IN (SELECT id FROM public.event_type WHERE lower(name) IN ('alarm-raised', 'alarm-cleared'));
    UPDATE public.system_event_rule SET clear_event_type_id = cleared
     WHERE clear_event_type_id IN (SELECT id FROM public.event_type WHERE lower(name) IN ('alarm-raised', 'alarm-cleared'));
END $$;

-- migrate:down

-- Which rules named such a type is not kept, so they stay on the platform's own
-- pair, which every version of the server takes.
SELECT 1;
