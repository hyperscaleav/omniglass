-- migrate:up

-- A command that nothing proves worked or failed ends sent-not-confirmed
-- (#4494): its request went out, or may have, and no reply or reading says
-- whether it took effect. Commands already recorded keep their status.
ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_status_check;
ALTER TABLE public.command ADD CONSTRAINT command_status_check
    CHECK (status = ANY (ARRAY['issued'::text, 'settled'::text, 'failed'::text, 'timed-out'::text, 'sent-not-confirmed'::text]));

-- migrate:down
-- A down migration has no status for these, so they read timed out: no evidence.
UPDATE public.command SET status = 'timed-out' WHERE status = 'sent-not-confirmed';
ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_status_check;
ALTER TABLE public.command ADD CONSTRAINT command_status_check
    CHECK (status = ANY (ARRAY['issued'::text, 'settled'::text, 'failed'::text, 'timed-out'::text]));
