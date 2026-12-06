-- migrate:up
-- The SSO re-check claims a link before it redeems the link's refresh token
-- (#3265): recheck_claimed_until is the moment the claim lapses. A pass claims
-- only an unclaimed or lapsed link and reads the token in the same statement,
-- so two servers never redeem one token, and a pass never redeems a token
-- another server has already rotated. Accepting or revoking the refresh, or a
-- failed one, releases the claim; a server that dies mid-pass leaves it to
-- lapse.
ALTER TABLE public.credential ADD COLUMN IF NOT EXISTS recheck_claimed_until timestamptz;

-- migrate:down
ALTER TABLE public.credential DROP COLUMN IF EXISTS recheck_claimed_until;
