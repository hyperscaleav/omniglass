-- migrate:up

-- A service keeps what it reports about a record on itself, under the
-- record's instance (#3820). Its own reads leave those rows out, so they must
-- know which instances are records for as long as the rows last. The unmatched
-- list lets a record go once it is past the list's bound or not heard for its
-- age, and the match lets go of an aged record too, but the record's rows stay
-- on the service. A relationship that names a record can go too: deleting the
-- component it links to takes it. kept_record is one row per record a service
-- has kept a row under, so a record's rows never turn back into the service's
-- own. A record is its key and its value, as the instance its rows are kept
-- under says, so two keys that share a value are two records. The retention
-- pass lets a row go once it marks nothing: the service holds no row under the
-- record, no relationship, live or ended, names it, and the unmatched list
-- does not hold it.
CREATE TABLE IF NOT EXISTS public.kept_record (
    service_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    key_id uuid NOT NULL REFERENCES public.property_type(id) ON DELETE CASCADE,
    value text NOT NULL,
    first_kept_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (service_id, key_id, value)
);

-- Every record a service has heard so far, and every record a relationship
-- names, live or ended: those on its unmatched list, those its match holds,
-- and those 20261222165501 moved rows under. A moved record that reports
-- nothing after the upgrade is marked only by its relationship, which
-- deleting the component it links to takes with it, so it is noted here.
INSERT INTO public.kept_record (service_id, key_id, value)
SELECT upstream_component_id, key_id, value FROM public.unmatched_record
UNION
SELECT service_id, key_id, value FROM public.service_record
UNION
SELECT upstream_component_id, key_id, value FROM public.manages_relationship
WHERE upstream_component_id IS NOT NULL AND key_id IS NOT NULL AND value IS NOT NULL
UNION
SELECT upstream_component_id, key_id, value FROM public.schedules_relationship
WHERE upstream_component_id IS NOT NULL AND key_id IS NOT NULL AND value IS NOT NULL
ORDER BY 1, 2, 3
ON CONFLICT DO NOTHING;

-- migrate:down

DROP TABLE IF EXISTS public.kept_record;
