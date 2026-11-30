-- migrate:up
-- #2891 (the architect's rulings of 2026-11-29, option A): a command type can
-- wait before an observation counts toward settlement, and can map a value
-- param's value to the value it intends and one it must pass through on the
-- way (set-outlet's reboot intends on through off). A type with a delay
-- settles only once a complete table read confirms its instance at or after
-- issue plus the delay (table_instance.last_observed_at, stamped on arrival),
-- since a property is stored only when it changes. The delay and the through
-- value an issue takes are stamped on its command, so settlement judges it on
-- what it was issued with. NULL everywhere is today's behavior.
ALTER TABLE public.command_type
    ADD COLUMN IF NOT EXISTS settle_after_seconds integer,
    ADD COLUMN IF NOT EXISTS value_map jsonb;

ALTER TABLE public.command
    ADD COLUMN IF NOT EXISTS settle_after_seconds integer,
    ADD COLUMN IF NOT EXISTS settle_through jsonb;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'command_type_settle_after_check') THEN
        ALTER TABLE public.command_type ADD CONSTRAINT command_type_settle_after_check CHECK (
            settle_after_seconds IS NULL OR (settle_after_seconds >= 0 AND settle_after_seconds < settle_window_seconds));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'command_type_value_map_check') THEN
        ALTER TABLE public.command_type ADD CONSTRAINT command_type_value_map_check CHECK (
            value_map IS NULL OR (value_param IS NOT NULL AND jsonb_typeof(value_map) = 'object'));
    END IF;
END $$;

-- migrate:down
ALTER TABLE public.command_type DROP CONSTRAINT IF EXISTS command_type_value_map_check;
ALTER TABLE public.command_type DROP CONSTRAINT IF EXISTS command_type_settle_after_check;
ALTER TABLE public.command DROP COLUMN IF EXISTS settle_through;
ALTER TABLE public.command DROP COLUMN IF EXISTS settle_after_seconds;
ALTER TABLE public.command_type DROP COLUMN IF EXISTS value_map;
ALTER TABLE public.command_type DROP COLUMN IF EXISTS settle_after_seconds;
