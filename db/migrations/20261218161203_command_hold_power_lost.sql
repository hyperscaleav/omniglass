-- migrate:up
-- #3634: power_lost is true when the component a command holds lost its power,
-- not only its link: its out-of-band endpoints (a BMC) go down with it, so they
-- are held too. False for a hold written before this column, which held only
-- the link, as before.

ALTER TABLE public.command_hold ADD COLUMN IF NOT EXISTS power_lost boolean DEFAULT false NOT NULL;

-- migrate:down
ALTER TABLE public.command_hold DROP COLUMN IF EXISTS power_lost;
