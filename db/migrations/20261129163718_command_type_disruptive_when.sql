-- migrate:up
-- #2891 (the architect's ruling of 2026-11-29 on ADR-2877 point 10): a
-- disruptive command type can hold only for some values of one param
-- (set-outlet holds what the outlet feeds on off and reboot, never on on):
-- {"param": <name>, "in": [<values>]}, NULL on a type that holds on every
-- issue, as before. The gateway holds it to the params_schema and to the
-- type being disruptive.
ALTER TABLE public.command_type
    ADD COLUMN IF NOT EXISTS disruptive_when jsonb;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'command_type_disruptive_when_check') THEN
        ALTER TABLE public.command_type ADD CONSTRAINT command_type_disruptive_when_check CHECK (
            disruptive_when IS NULL OR (disruptive AND jsonb_typeof(disruptive_when) = 'object'));
    END IF;
END $$;

-- migrate:down
ALTER TABLE public.command_type DROP CONSTRAINT IF EXISTS command_type_disruptive_when_check;
ALTER TABLE public.command_type DROP COLUMN IF EXISTS disruptive_when;
