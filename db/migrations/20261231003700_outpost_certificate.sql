-- migrate:up

-- #1250: an outpost signs in to the bus with a certificate of its own. The
-- credential keeps the SHA-256 of the certificate's public key, so a renewed
-- certificate over the same key needs no write, and removing the row ends
-- every certificate the outpost holds. An outpost's enrollment token is used
-- once this row exists beside it.
ALTER TABLE public.credential DROP CONSTRAINT IF EXISTS credential_kind_check;
ALTER TABLE public.credential ADD CONSTRAINT credential_kind_check
    CHECK (kind = ANY (ARRAY['bearer'::text, 'password'::text, 'oidc'::text, 'certificate'::text]));
CREATE UNIQUE INDEX IF NOT EXISTS credential_one_certificate_key
    ON public.credential (user_id) WHERE kind = 'certificate';

-- migrate:down
DROP INDEX IF EXISTS public.credential_one_certificate_key;
DELETE FROM public.credential WHERE kind = 'certificate';
ALTER TABLE public.credential DROP CONSTRAINT IF EXISTS credential_kind_check;
ALTER TABLE public.credential ADD CONSTRAINT credential_kind_check
    CHECK (kind = ANY (ARRAY['bearer'::text, 'password'::text, 'oidc'::text]));
