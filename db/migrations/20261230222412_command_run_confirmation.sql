-- migrate:up

-- What tells a reading taken after a command ran from one taken before
-- (#4335, #4348). run_listed_by names the outpost that reported the run, when
-- that outpost also sends, with each reading, the ids of the commands it had
-- run before the reading started: a reading of its own that leaves the command
-- out was taken before the run. It is empty when the report cannot say the
-- command ran, so only a reading that arrives after the report counts, and
-- null for a command with no report, or one an outpost that sends no ids ran.
-- confirmed_at is the time a command shows for the value that confirmed it. A
-- reading that arrives before the report sets it, and the report settles the
-- command on it. changed_by is set when a reading that does not list the command
-- changed the value to the intended one before the report arrived: the outpost
-- that sent it, or empty for a push. The report settles the command on it when
-- another outpost ran the command, and the value still holds.
ALTER TABLE public.command ADD COLUMN IF NOT EXISTS run_listed_by text;
ALTER TABLE public.command ADD COLUMN IF NOT EXISTS confirmed_at timestamp with time zone;
ALTER TABLE public.command ADD COLUMN IF NOT EXISTS changed_by text;

-- migrate:down
ALTER TABLE public.command DROP COLUMN IF EXISTS changed_by;
ALTER TABLE public.command DROP COLUMN IF EXISTS confirmed_at;
ALTER TABLE public.command DROP COLUMN IF EXISTS run_listed_by;
