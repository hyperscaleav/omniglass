-- migrate:up

-- #3209 (epic #3200, ADR-3200): a standard rule may declare the rules of its
-- standard whose alarms its own explains on a slot both name (a routing
-- mismatch explains the no-picture it causes), onto #2895's root model.
-- Correlation by declaration only: no inference from timing.
ALTER TABLE public.standard_rule ADD COLUMN IF NOT EXISTS explains text[] NOT NULL DEFAULT '{}';

-- migrate:down

ALTER TABLE public.standard_rule DROP COLUMN IF EXISTS explains;
