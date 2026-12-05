-- migrate:up

-- The platform guest (#3226): the one person guest sign-in starts a session
-- for, seeded by the boot seed with the guest role and no password. The mark,
-- not the username, says which person it is, so an install's own person named
-- guest is never mistaken for it; at most one person carries it.
ALTER TABLE public.person ADD COLUMN IF NOT EXISTS platform_guest boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX IF NOT EXISTS person_platform_guest_one ON public.person (platform_guest) WHERE platform_guest;

-- migrate:down

DROP INDEX IF EXISTS public.person_platform_guest_one;
ALTER TABLE public.person DROP COLUMN IF EXISTS platform_guest;
