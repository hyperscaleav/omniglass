-- migrate:up

-- A system event rule carries a version, as every other rule kind does
-- (#3333): it starts at 1 and bumps on every update that changes the rule.
-- Idempotent.
ALTER TABLE public.system_event_rule ADD COLUMN IF NOT EXISTS version integer NOT NULL DEFAULT 1;

-- migrate:down

ALTER TABLE public.system_event_rule DROP COLUMN IF EXISTS version;
