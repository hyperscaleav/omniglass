-- migrate:up

-- #1250: an outpost's token went over an unencrypted connection until now, so
-- none of them is trusted past this point. Every outpost is enrolled again.
DELETE FROM public.credential
WHERE kind = 'bearer' AND user_id IN (SELECT user_id FROM public.outpost);

-- migrate:down

-- The old tokens are gone for good: enroll the outposts again.
SELECT 1;
