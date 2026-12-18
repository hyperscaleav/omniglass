-- migrate:up

-- A power cycle is judged on the outlet or port it goes through, which is the
-- upstream's: its series owner is via_component_id, not the component that was
-- asked. Settling one finds the issued power cycles of one upstream at one
-- instance. Without this index that find reads every issued command of the
-- type, which grows with the square of a bulk cycle.
CREATE INDEX IF NOT EXISTS command_issued_power_via_idx
    ON public.command (via_component_id, command_type_id, target_instance)
    WHERE status = 'issued' AND relationship_type = 'power';

-- migrate:down

DROP INDEX IF EXISTS public.command_issued_power_via_idx;
