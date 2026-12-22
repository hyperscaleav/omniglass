-- migrate:up

-- A service keeps what it reports about a record on itself, under the
-- record's instance (#3820). Its own reads leave those rows out, so they must
-- know which instances are records for as long as the rows last. The unmatched
-- list lets a record go once it is past the list's bound or not heard for its
-- age, and the match lets go of an aged record too, but the record's rows stay
-- on the service. kept_record is one row per record a service
-- has kept a row under, never let go of while the service lasts, so a
-- record's rows never turn back into the service's own. A record is its key
-- and its value, as the instance its rows are kept under says, so two keys
-- that share a value are two records. It grows with the records a service has
-- ever reported, as its rows under them do.
CREATE TABLE IF NOT EXISTS public.kept_record (
    service_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    key_id uuid NOT NULL REFERENCES public.property_type(id) ON DELETE CASCADE,
    value text NOT NULL,
    first_kept_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (service_id, key_id, value)
);

-- Every record a service has heard so far: those on its unmatched list and
-- those its match holds.
INSERT INTO public.kept_record (service_id, key_id, value)
SELECT upstream_component_id, key_id, value FROM public.unmatched_record
UNION
SELECT service_id, key_id, value FROM public.service_record
ORDER BY 1, 2, 3
ON CONFLICT DO NOTHING;

-- migrate:down

DROP TABLE IF EXISTS public.kept_record;
