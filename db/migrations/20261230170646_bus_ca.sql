-- migrate:up

-- #1250: the bus's certificate authority (CA), which encrypts the connection
-- between the server and its outposts. One row for the install, so every server
-- on this database signs with the same CA. The private key is sealed under the
-- encryption key.
CREATE TABLE IF NOT EXISTS public.bus_ca (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    certificate text NOT NULL,
    key_sealed jsonb NOT NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now()
);

-- migrate:down

DROP TABLE IF EXISTS public.bus_ca;
