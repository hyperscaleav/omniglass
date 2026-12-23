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
-- under says, so two keys that share a value are two records. key_id has no
-- foreign key: deleting a key's property type leaves the rows kept under it,
-- so their notes must stay.
--
-- linked is whether a relationship ever named the record, live or ended. What
-- is kept under such a record keeps its last values, as a component's own do.
-- What is kept under one never linked goes once the service has not reported
-- the record for that kind's retention window, and its note with it. heard_at
-- is when it was last reported, brought up to date by the retention pass
-- (PruneKeptRecords), never by a landing.
CREATE TABLE IF NOT EXISTS public.kept_record (
    service_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    key_id uuid NOT NULL,
    value text NOT NULL,
    linked boolean NOT NULL DEFAULT false,
    heard_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (service_id, key_id, value)
);

-- Every record a service has heard so far, and every record a relationship
-- names, live or ended: those on its unmatched list, those its match holds,
-- and those 20261222165501 moved rows under. A moved record that reports
-- nothing after the upgrade is marked only by its relationship, which
-- deleting the component it links to takes with it, so it is noted here.
-- match_ended remembers a record a person ended the link of, though the ended
-- relationship was purged since. heard_at starts at the upgrade, so every
-- record gets a whole window from there.
INSERT INTO public.kept_record (service_id, key_id, value, linked)
SELECT r.service_id, r.key_id, r.value, bool_or(r.linked) FROM (
    SELECT upstream_component_id AS service_id, key_id, value, false AS linked FROM public.unmatched_record
    UNION ALL
    SELECT service_id, key_id, value, false FROM public.service_record
    UNION ALL
    SELECT service_id, key_id, value, true FROM public.match_ended
    UNION ALL
    SELECT upstream_component_id, key_id, value, true FROM public.manages_relationship
    UNION ALL
    SELECT upstream_component_id, key_id, value, true FROM public.schedules_relationship) r
WHERE r.service_id IS NOT NULL AND r.key_id IS NOT NULL AND r.value IS NOT NULL
GROUP BY 1, 2, 3
ORDER BY 1, 2, 3
ON CONFLICT DO NOTHING;

-- A new relationship notes its record as linked, whoever makes it. The
-- relationship itself cannot say so for good: deleting the component it links
-- to takes it, and so does a purge.
CREATE OR REPLACE FUNCTION public.kept_record_linked() RETURNS trigger
    LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.kept_record AS k (service_id, key_id, value, linked)
  SELECT DISTINCT a.upstream_component_id, a.key_id, a.value, true FROM added a
  WHERE a.upstream_component_id IS NOT NULL AND a.key_id IS NOT NULL AND a.value IS NOT NULL
  ORDER BY 1, 2, 3
  ON CONFLICT (service_id, key_id, value) DO UPDATE SET linked = true WHERE NOT k.linked;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS kept_record_linked ON public.manages_relationship;
CREATE TRIGGER kept_record_linked AFTER INSERT ON public.manages_relationship
    REFERENCING NEW TABLE AS added FOR EACH STATEMENT EXECUTE FUNCTION public.kept_record_linked();
DROP TRIGGER IF EXISTS kept_record_linked ON public.schedules_relationship;
CREATE TRIGGER kept_record_linked AFTER INSERT ON public.schedules_relationship
    REFERENCING NEW TABLE AS added FOR EACH STATEMENT EXECUTE FUNCTION public.kept_record_linked();

-- migrate:down

DROP TRIGGER IF EXISTS kept_record_linked ON public.schedules_relationship;
DROP TRIGGER IF EXISTS kept_record_linked ON public.manages_relationship;
DROP FUNCTION IF EXISTS public.kept_record_linked();
DROP TABLE IF EXISTS public.kept_record;
