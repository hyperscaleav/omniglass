-- migrate:up
-- #2890 (ADR-2877 point 9): a command type that acts on one instance names
-- the param that carries it (a PDU's outlet), so an issue records its intended
-- value at that instance and settles on that instance's observed series from
-- whichever endpoint reads it. NULL on a type that names no instance.
ALTER TABLE public.command_type
    ADD COLUMN IF NOT EXISTS instance_param text;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'command_type_instance_param_check') THEN
        ALTER TABLE public.command_type ADD CONSTRAINT command_type_instance_param_check CHECK (
            instance_param IS NULL OR char_length(instance_param) BETWEEN 1 AND 64);
    END IF;
END $$;

-- migrate:down
ALTER TABLE public.command_type DROP CONSTRAINT IF EXISTS command_type_instance_param_check;
ALTER TABLE public.command_type DROP COLUMN IF EXISTS instance_param;
