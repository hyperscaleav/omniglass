-- migrate:up
-- #3889 (ADR-3889 point 5): a command through a link a match made needs the
-- platform's grant too, unless the link stands on the component's own word.
-- A value the component's own outpost read from its endpoint is its own word;
-- one pushed to /telemetry:push is not, since whoever may push to the
-- component could send any value. The property row does not say which lane
-- wrote it, so match_value keeps it: polled is true only while the stored
-- value is one the component's own outpost reads. Any other write of the row
-- clears it, and the outpost lane sets it for each reading it carries, landed
-- or not. A row from before this has no lane to read, so it starts false and
-- fails closed until the outpost's next reading of the same value.
ALTER TABLE public.match_value ADD COLUMN IF NOT EXISTS polled boolean NOT NULL DEFAULT false;

CREATE OR REPLACE FUNCTION public.match_value_keep() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM public.match_key) THEN
    RETURN NULL;
  END IF;
  INSERT INTO public.match_value AS v (component_id, system_id, key_id, declared, value, seen_ts)
  SELECT DISTINCT ON (coalesce(a.component_id, a.system_id), a.property_type_id, a.provenance)
    a.component_id, a.system_id, a.property_type_id, a.provenance = 'declared',
    CASE WHEN char_length(a.value #>> '{}') BETWEEN 1 AND 256 THEN a.value #>> '{}' END, a.ts
  FROM added a JOIN public.match_key k ON k.id = a.property_type_id
  WHERE a.owner_kind IN ('component', 'system') AND a.instance = '' AND a.upstream_component_id IS NULL
    AND a.provenance IN ('observed', 'declared')
  ORDER BY coalesce(a.component_id, a.system_id), a.property_type_id, a.provenance, a.ts DESC, a.id DESC
  ON CONFLICT (owner_id, key_id, declared) DO UPDATE SET value = excluded.value, seen_ts = excluded.seen_ts, polled = false
    WHERE excluded.seen_ts > v.seen_ts OR (excluded.seen_ts = v.seen_ts AND v.value IS DISTINCT FROM excluded.value);
  RETURN NULL;
END
$f$;

-- migrate:down
CREATE OR REPLACE FUNCTION public.match_value_keep() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM public.match_key) THEN
    RETURN NULL;
  END IF;
  INSERT INTO public.match_value AS v (component_id, system_id, key_id, declared, value, seen_ts)
  SELECT DISTINCT ON (coalesce(a.component_id, a.system_id), a.property_type_id, a.provenance)
    a.component_id, a.system_id, a.property_type_id, a.provenance = 'declared',
    CASE WHEN char_length(a.value #>> '{}') BETWEEN 1 AND 256 THEN a.value #>> '{}' END, a.ts
  FROM added a JOIN public.match_key k ON k.id = a.property_type_id
  WHERE a.owner_kind IN ('component', 'system') AND a.instance = '' AND a.upstream_component_id IS NULL
    AND a.provenance IN ('observed', 'declared')
  ORDER BY coalesce(a.component_id, a.system_id), a.property_type_id, a.provenance, a.ts DESC, a.id DESC
  ON CONFLICT (owner_id, key_id, declared) DO UPDATE SET value = excluded.value, seen_ts = excluded.seen_ts
    WHERE excluded.seen_ts > v.seen_ts OR (excluded.seen_ts = v.seen_ts AND v.value IS DISTINCT FROM excluded.value);
  RETURN NULL;
END
$f$;
ALTER TABLE public.match_value DROP COLUMN IF EXISTS polled;
