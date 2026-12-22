-- migrate:up

-- A match never does what you could not do by hand (#3889, ADR-3889.2). A
-- value a person typed links a record on its own only when that person could
-- have made the link by hand, so a typed value says who typed it.

-- Who typed a declared value: the person's user id. Null on every other row,
-- and on a declared row written before this, whose author only the audit log
-- knows. No foreign key: a purged person's values keep the id as history, as
-- source_conduit_id does. Nullable with no default, so the add rewrites
-- nothing.
ALTER TABLE public.property ADD COLUMN IF NOT EXISTS declared_by uuid;

-- The same for the typed value the match compares (declared true): who typed
-- the latest one. Null for a reported value, and for a typed one whose author
-- is not known.
ALTER TABLE public.match_value ADD COLUMN IF NOT EXISTS declared_by uuid;

-- Whether a link a match made carries a command on the grant of the component
-- it is for alone (#3889): true when it stands on what the thing said of
-- itself, on a link that is trusted, or on a value typed by someone who could
-- have made the link by hand. A link made by a match from any other typed
-- value is not trusted, and a command through it also needs command:issue on
-- the component that manages. The pass sets it on every link it makes; the
-- default is the safe answer.
ALTER TABLE public.manages_match ADD COLUMN IF NOT EXISTS trusted boolean NOT NULL DEFAULT false;

-- typed: one candidate was found, by a value a person typed who could not have
-- made the link by hand. It waits for someone who can (an Approvals item).
ALTER TABLE public.service_record DROP CONSTRAINT IF EXISTS service_record_outcome_check;
ALTER TABLE public.service_record ADD CONSTRAINT service_record_outcome_check
  CHECK (outcome IN ('matched', 'no_field', 'none', 'several', 'shared', 'disagrees', 'unlinked', 'no_location', 'loop', 'typed'));
-- The records that wait for an approver, read by the service, now take in
-- those that wait on a typed value too.
DROP INDEX IF EXISTS public.service_record_waiting_idx;
CREATE INDEX IF NOT EXISTS service_record_waiting_idx ON public.service_record (service_id) WHERE outcome IN ('several', 'shared', 'typed') OR moved;

-- match_value_keep as before, now keeping who typed the value too.
CREATE OR REPLACE FUNCTION public.match_value_keep() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM public.match_key) THEN
    RETURN NULL;
  END IF;
  INSERT INTO public.match_value AS v (component_id, system_id, key_id, declared, value, seen_ts, declared_by)
  SELECT DISTINCT ON (coalesce(a.component_id, a.system_id), a.property_type_id, a.provenance)
    a.component_id, a.system_id, a.property_type_id, a.provenance = 'declared',
    CASE WHEN char_length(a.value #>> '{}') BETWEEN 1 AND 256 THEN a.value #>> '{}' END, a.ts, a.declared_by
  FROM added a JOIN public.match_key k ON k.id = a.property_type_id
  WHERE a.owner_kind IN ('component', 'system') AND a.instance = '' AND a.upstream_component_id IS NULL
    AND a.provenance IN ('observed', 'declared')
  ORDER BY coalesce(a.component_id, a.system_id), a.property_type_id, a.provenance, a.ts DESC, a.id DESC
  ON CONFLICT (owner_id, key_id, declared) DO UPDATE SET value = excluded.value, seen_ts = excluded.seen_ts, declared_by = excluded.declared_by
    WHERE excluded.seen_ts > v.seen_ts OR (excluded.seen_ts = v.seen_ts AND
      (v.value IS DISTINCT FROM excluded.value OR v.declared_by IS DISTINCT FROM excluded.declared_by));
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

DROP INDEX IF EXISTS public.service_record_waiting_idx;
CREATE INDEX IF NOT EXISTS service_record_waiting_idx ON public.service_record (service_id) WHERE outcome IN ('several', 'shared') OR moved;

-- A record that waited on a typed value reads as matched again, the outcome
-- the pass gave it before.
UPDATE public.service_record SET outcome = 'matched' WHERE outcome = 'typed';
ALTER TABLE public.service_record DROP CONSTRAINT IF EXISTS service_record_outcome_check;
ALTER TABLE public.service_record ADD CONSTRAINT service_record_outcome_check
  CHECK (outcome IN ('matched', 'no_field', 'none', 'several', 'shared', 'disagrees', 'unlinked', 'no_location', 'loop'));

ALTER TABLE public.manages_match DROP COLUMN IF EXISTS trusted;
ALTER TABLE public.match_value DROP COLUMN IF EXISTS declared_by;
ALTER TABLE public.property DROP COLUMN IF EXISTS declared_by;
