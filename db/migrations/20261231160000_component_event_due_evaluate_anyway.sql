-- migrate:up

-- A due mark left by a change of what a component is connected to asks for the
-- series to be evaluated though its newest sample was evaluated before (#4411).
-- The mark has to say so itself: the wake that says it too can be lost. So does
-- what was taken away: lost_ports is the ports that lost a network link, which
-- the evaluation needs to tell an alarm whose cause is gone.
ALTER TABLE public.component_event_due ADD COLUMN IF NOT EXISTS evaluate_anyway boolean NOT NULL DEFAULT false;
ALTER TABLE public.component_event_due ADD COLUMN IF NOT EXISTS lost_ports text[];

-- migrate:down

ALTER TABLE public.component_event_due DROP COLUMN IF EXISTS lost_ports;
ALTER TABLE public.component_event_due DROP COLUMN IF EXISTS evaluate_anyway;
