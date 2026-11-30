-- migrate:up
-- #2891 (the architect's rulings of 2026-11-29 on ADR-2877 point 10): a
-- command type says where its intended value comes from. value_param names
-- the param that carries it (set-outlet's state); intended_value is the one
-- value every issue of the type opens (a fixed command). Each needs a target,
-- the two are exclusive, and the gateway holds each to the target's schema.
-- NULL on a type that takes its value from the issue's body, as before.
ALTER TABLE public.command_type
    ADD COLUMN IF NOT EXISTS value_param text,
    ADD COLUMN IF NOT EXISTS intended_value jsonb;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'command_type_value_param_check') THEN
        ALTER TABLE public.command_type ADD CONSTRAINT command_type_value_param_check CHECK (
            value_param IS NULL OR char_length(value_param) BETWEEN 1 AND 64);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'command_type_value_source_check') THEN
        ALTER TABLE public.command_type ADD CONSTRAINT command_type_value_source_check CHECK (
            value_param IS NULL OR intended_value IS NULL);
    END IF;
END $$;

-- migrate:down
ALTER TABLE public.command_type DROP CONSTRAINT IF EXISTS command_type_value_source_check;
ALTER TABLE public.command_type DROP CONSTRAINT IF EXISTS command_type_value_param_check;
ALTER TABLE public.command_type DROP COLUMN IF EXISTS intended_value;
ALTER TABLE public.command_type DROP COLUMN IF EXISTS value_param;
