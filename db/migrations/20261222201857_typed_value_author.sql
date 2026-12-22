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

-- Whether the value is one the component's own outpost read from it, the one
-- kind of value that proves by itself what the component is. Whoever may push
-- telemetry for a component could send any value, so a pushed one is not. The
-- outpost lane sets it for each reading it carries, landed or not, and any
-- write of another value clears it. A value from before this has no lane to
-- read, so it starts false until the outpost's next reading.
ALTER TABLE public.match_value ADD COLUMN IF NOT EXISTS polled boolean NOT NULL DEFAULT false;

-- The same for a compared field of a service's record: an outpost read it from
-- the service, rather than somebody pushed it.
ALTER TABLE public.service_record_field ADD COLUMN IF NOT EXISTS polled boolean NOT NULL DEFAULT false;

-- Whether a link a match made carries a command on the grant of the component
-- it is for alone (#3889): true while it stands on what the thing said of
-- itself, on another link that is trusted, or on a value typed by someone who
-- could have made the link by hand. The pass sets it on every link it makes
-- and each time it finds one again. A link made before this starts false: its
-- typist was never kept, and nothing says whether a value it stands on was
-- read or pushed. A command through it also needs command:issue on the
-- component that manages, until the pass finds it on a value an outpost read.
ALTER TABLE public.manages_match ADD COLUMN IF NOT EXISTS trusted boolean NOT NULL DEFAULT false;

-- typed: one candidate was found, but by a value someone typed or pushed who is
-- not known to be able to make the link by hand. It waits for someone who can
-- (an Approvals item).
ALTER TABLE public.service_record DROP CONSTRAINT IF EXISTS service_record_outcome_check;
ALTER TABLE public.service_record ADD CONSTRAINT service_record_outcome_check
  CHECK (outcome IN ('matched', 'no_field', 'none', 'several', 'shared', 'disagrees', 'unlinked', 'no_location', 'loop', 'typed'));
-- The records that wait for an approver, read by the service, now take in
-- those that wait on a typed value too.
DROP INDEX IF EXISTS public.service_record_waiting_idx;
CREATE INDEX IF NOT EXISTS service_record_waiting_idx ON public.service_record (service_id) WHERE outcome IN ('several', 'shared', 'typed') OR moved;

-- match_value_keep as before, now keeping who typed the value too, and letting
-- go of the polled mark when the value becomes another. A value dated later than
-- it arrived counts from when it arrived, so one sent with a date to come never
-- outranks every reading after it.
CREATE OR REPLACE FUNCTION public.match_value_keep() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM public.match_key) THEN
    RETURN NULL;
  END IF;
  INSERT INTO public.match_value AS v (component_id, system_id, key_id, declared, value, seen_ts, declared_by)
  SELECT DISTINCT ON (coalesce(a.component_id, a.system_id), a.property_type_id, a.provenance)
    a.component_id, a.system_id, a.property_type_id, a.provenance = 'declared',
    CASE WHEN char_length(a.value #>> '{}') BETWEEN 1 AND 256 THEN a.value #>> '{}' END, least(a.ts, now()), a.declared_by
  FROM added a JOIN public.match_key k ON k.id = a.property_type_id
  WHERE a.owner_kind IN ('component', 'system') AND a.instance = '' AND a.upstream_component_id IS NULL
    AND a.provenance IN ('observed', 'declared')
  ORDER BY coalesce(a.component_id, a.system_id), a.property_type_id, a.provenance, a.ts DESC, a.id DESC
  ON CONFLICT (owner_id, key_id, declared) DO UPDATE SET value = excluded.value, seen_ts = excluded.seen_ts, declared_by = excluded.declared_by,
      polled = v.polled AND v.value IS NOT DISTINCT FROM excluded.value
    WHERE excluded.seen_ts > v.seen_ts OR (excluded.seen_ts = v.seen_ts AND
      (v.value IS DISTINCT FROM excluded.value OR v.declared_by IS DISTINCT FROM excluded.declared_by));
  RETURN NULL;
END
$f$;

-- A value is looked at again when whose word it is changes, not only when the
-- value does: a value typed again by someone else, or one an outpost now reads.
DROP TRIGGER IF EXISTS match_due_value_changed ON public.match_value;
CREATE TRIGGER match_due_value_changed AFTER UPDATE OF value, declared_by, polled ON public.match_value
  FOR EACH ROW WHEN (OLD.value IS DISTINCT FROM NEW.value OR OLD.declared_by IS DISTINCT FROM NEW.declared_by OR OLD.polled IS DISTINCT FROM NEW.polled)
  EXECUTE FUNCTION public.match_due_value();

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

DROP TRIGGER IF EXISTS match_due_value_changed ON public.match_value;
CREATE TRIGGER match_due_value_changed AFTER UPDATE OF value ON public.match_value
  FOR EACH ROW WHEN (OLD.value IS DISTINCT FROM NEW.value) EXECUTE FUNCTION public.match_due_value();

DROP INDEX IF EXISTS public.service_record_waiting_idx;
CREATE INDEX IF NOT EXISTS service_record_waiting_idx ON public.service_record (service_id) WHERE outcome IN ('several', 'shared') OR moved;

-- A record that waited on a typed value reads as matched again, the outcome
-- the pass gave it before.
UPDATE public.service_record SET outcome = 'matched' WHERE outcome = 'typed';
ALTER TABLE public.service_record DROP CONSTRAINT IF EXISTS service_record_outcome_check;
ALTER TABLE public.service_record ADD CONSTRAINT service_record_outcome_check
  CHECK (outcome IN ('matched', 'no_field', 'none', 'several', 'shared', 'disagrees', 'unlinked', 'no_location', 'loop'));

ALTER TABLE public.manages_match DROP COLUMN IF EXISTS trusted;
ALTER TABLE public.service_record_field DROP COLUMN IF EXISTS polled;
ALTER TABLE public.match_value DROP COLUMN IF EXISTS polled;
ALTER TABLE public.match_value DROP COLUMN IF EXISTS declared_by;
ALTER TABLE public.property DROP COLUMN IF EXISTS declared_by;
