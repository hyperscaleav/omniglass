-- migrate:up

-- Records link to components and systems by the driver's match (#3760, Epic
-- #3624). A driver's match line compares a field of a record with a field of
-- a component or system. These tables hold both sides by value, for the
-- fields some driver compares and no others, so a match is a lookup.

-- The property types some driver's match line reads, on either side. Written
-- when a driver is saved. refilled is false until the matching pass has read
-- the values that were landing while the driver was being saved.
CREATE TABLE IF NOT EXISTS public.match_key (
    id uuid PRIMARY KEY REFERENCES public.property_type(id) ON DELETE CASCADE,
    added_at timestamp with time zone NOT NULL DEFAULT now(),
    refilled boolean NOT NULL DEFAULT false
);

-- What a component or system says of itself now, for the compared fields: the
-- value it reported (declared false) and the value a person typed (declared
-- true), each the series' latest. Null is a value a person cleared, or one too
-- long to compare. A value a service sent is not here: it is the service's
-- record's field, below. seen_ts is the row's own time, so a late sample does
-- not replace a newer one.
CREATE TABLE IF NOT EXISTS public.match_value (
    component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    owner_id uuid GENERATED ALWAYS AS (coalesce(component_id, system_id)) STORED NOT NULL,
    key_id uuid NOT NULL REFERENCES public.match_key(id) ON DELETE CASCADE,
    declared boolean NOT NULL,
    value text,
    seen_ts timestamp with time zone NOT NULL,
    PRIMARY KEY (owner_id, key_id, declared),
    CONSTRAINT match_value_owner_check CHECK ((component_id IS NULL) <> (system_id IS NULL))
);
CREATE INDEX IF NOT EXISTS match_value_value_idx ON public.match_value (value, key_id) WHERE value IS NOT NULL;
CREATE INDEX IF NOT EXISTS match_value_component_idx ON public.match_value (component_id) WHERE component_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS match_value_system_idx ON public.match_value (system_id) WHERE system_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS match_value_key_idx ON public.match_value (key_id);

-- A record a service reported with a compared field, linked or not, or an
-- unmatched one with values to show, and what the matching pass found for it.
-- Every record a driver can match is kept, however many: the unmatched list's
-- bound is what a person reads, not what the pass looks at. outcome is null until the pass has looked.
-- line is the match line that decided (or the first one tried), field_key_id
-- and said_value the record's field it looked up, found how many components
-- or systems it found, and candidate_ids the first of them. heard_at is when
-- the service last reported it, to the day: a record not heard for the
-- unmatched list's age goes, unless a live link names it.
CREATE TABLE IF NOT EXISTS public.service_record (
    service_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    key_id uuid NOT NULL REFERENCES public.property_type(id) ON DELETE CASCADE,
    value text NOT NULL,
    outcome text,
    line text,
    field_key_id uuid REFERENCES public.property_type(id) ON DELETE SET NULL,
    said_value text,
    target_kind text,
    found integer NOT NULL DEFAULT 0,
    candidate_ids uuid[] NOT NULL DEFAULT '{}',
    decided_at timestamp with time zone,
    heard_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (service_id, key_id, value),
    CONSTRAINT service_record_outcome_check CHECK (outcome IN ('matched', 'no_field', 'none', 'several', 'shared', 'disagrees', 'unlinked', 'no_location', 'loop')),
    CONSTRAINT service_record_target_kind_check CHECK (target_kind IN ('component', 'system'))
);
CREATE INDEX IF NOT EXISTS service_record_key_idx ON public.service_record (key_id);
CREATE INDEX IF NOT EXISTS service_record_heard_idx ON public.service_record (service_id, heard_at);
CREATE INDEX IF NOT EXISTS service_record_field_key_idx ON public.service_record (field_key_id) WHERE field_key_id IS NOT NULL;
-- What a service's records were found to match, so two of them on one thing
-- are seen.
CREATE INDEX IF NOT EXISTS service_record_found_idx ON public.service_record (service_id, (candidate_ids[1])) WHERE outcome IN ('matched', 'shared');

-- The fields of that record. Compared ones are those a match line compares,
-- and its make and model so a person can tell what it is. An unmatched record
-- also keeps the latest value of each metric and property it sent, with no
-- history, for a person to read; those are not compared, and are let go when
-- it links. Written only when a value changed.
CREATE TABLE IF NOT EXISTS public.service_record_field (
    service_id uuid NOT NULL,
    key_id uuid NOT NULL,
    value text NOT NULL,
    property_type_id uuid REFERENCES public.property_type(id) ON DELETE CASCADE,
    metric_type_id uuid REFERENCES public.metric_type(id) ON DELETE CASCADE,
    field_key_id uuid GENERATED ALWAYS AS (coalesce(property_type_id, metric_type_id)) STORED NOT NULL,
    compared boolean NOT NULL,
    said_value text NOT NULL,
    PRIMARY KEY (service_id, key_id, value, field_key_id),
    FOREIGN KEY (service_id, key_id, value) REFERENCES public.service_record (service_id, key_id, value) ON DELETE CASCADE,
    CONSTRAINT service_record_field_value_check CHECK (char_length(said_value) BETWEEN 1 AND 256),
    CONSTRAINT service_record_field_type_check CHECK ((property_type_id IS NULL) <> (metric_type_id IS NULL)),
    CONSTRAINT service_record_field_compared_check CHECK (NOT compared OR property_type_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS service_record_field_value_idx ON public.service_record_field (said_value, field_key_id) WHERE compared;
CREATE INDEX IF NOT EXISTS service_record_field_property_idx ON public.service_record_field (property_type_id) WHERE property_type_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS service_record_field_metric_idx ON public.service_record_field (metric_type_id) WHERE metric_type_id IS NOT NULL;

-- What the matching pass has to look at again: a record, a whole service, a
-- component or system whose values or place changed, or a value that is no
-- longer there. A row naming nothing is every service. Append only, with no
-- key and no foreign key, so a landing never waits on the pass. The pass reads
-- the rows and deletes them in one transaction. A row in a round that kept
-- failing is set aside: tries counts the failures, and it is read again, in a
-- smaller round, once held_until has passed.
CREATE TABLE IF NOT EXISTS public.match_due (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    service_id uuid,
    key_id uuid,
    value text,
    component_id uuid,
    system_id uuid,
    field_key_id uuid,
    said_value text,
    tries integer NOT NULL DEFAULT 0,
    held_until timestamp with time zone
);
CREATE INDEX IF NOT EXISTS match_due_held_idx ON public.match_due (tries, id) WHERE tries > 0;

-- What a link made by a match stands on: the line that made it, and the link
-- the value that proved it came through, null when the component, the system
-- or a person said it. The proof has no foreign key: one that is purged must
-- leave its id here, so a link whose proof is gone never reads as proven by
-- itself.
CREATE TABLE IF NOT EXISTS public.manages_match (
    relationship_id uuid PRIMARY KEY REFERENCES public.manages_relationship(id) ON DELETE CASCADE,
    line text NOT NULL,
    proof_relationship_id uuid
);

-- What a person ended: a record of a service, and the component or system its
-- manages relationship led to, whoever made it. The match never makes that
-- relationship again, even once the ended row is purged. A match makes no
-- other type, so no other type is kept here.
CREATE TABLE IF NOT EXISTS public.match_ended (
    service_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    key_id uuid NOT NULL REFERENCES public.property_type(id) ON DELETE CASCADE,
    value text NOT NULL,
    component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    target_id uuid GENERATED ALWAYS AS (coalesce(component_id, system_id)) STORED NOT NULL,
    ended_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (service_id, key_id, value, target_id),
    CONSTRAINT match_ended_target_check CHECK ((component_id IS NULL) <> (system_id IS NULL))
);

-- Where a system is: its own location, or the nearest one above it.
CREATE OR REPLACE FUNCTION public.system_place(of uuid) RETURNS uuid
LANGUAGE sql STABLE AS $f$
  WITH RECURSIVE up(id, parent_id, location_id, n) AS (
    SELECT s.id, s.parent_id, s.location_id, 1 FROM public.system s WHERE s.id = of
    UNION ALL
    SELECT s.id, s.parent_id, s.location_id, up.n + 1 FROM public.system s JOIN up ON s.id = up.parent_id
      WHERE up.location_id IS NULL AND up.n < 64
  )
  SELECT location_id FROM up WHERE location_id IS NOT NULL ORDER BY n LIMIT 1
$f$;

-- Where a component's own chain puts it: its own location, or the nearest one
-- above it. Null when none of them has one.
CREATE OR REPLACE FUNCTION public.component_chain_place(of uuid) RETURNS uuid
LANGUAGE sql STABLE AS $f$
  WITH RECURSIVE up(id, parent_id, location_id, n) AS (
    SELECT c.id, c.parent_id, c.location_id, 1 FROM public.component c WHERE c.id = of
    UNION ALL
    SELECT c.id, c.parent_id, c.location_id, up.n + 1 FROM public.component c JOIN up ON c.id = up.parent_id
      WHERE up.location_id IS NULL AND up.n < 64
  )
  SELECT location_id FROM up WHERE location_id IS NOT NULL ORDER BY n LIMIT 1
$f$;

-- Where a component is: as its chain says, else where its primary system is.
CREATE OR REPLACE FUNCTION public.component_place(of uuid) RETURNS uuid
LANGUAGE sql STABLE AS $f$
  SELECT coalesce(public.component_chain_place(of),
    (SELECT public.system_place(m.system_id) FROM public.system_member m WHERE m.component_id = of AND m.is_primary LIMIT 1))
$f$;

-- Whether a location is another or sits below it.
CREATE OR REPLACE FUNCTION public.location_within(inner_id uuid, outer_id uuid) RETURNS boolean
LANGUAGE sql STABLE AS $f$
  WITH RECURSIVE up(id, parent_id) AS (
    SELECT l.id, l.parent_id FROM public.location l WHERE l.id = inner_id
    UNION
    SELECT l.id, l.parent_id FROM public.location l JOIN up ON l.id = up.parent_id
  )
  SELECT EXISTS (SELECT 1 FROM up WHERE id = outer_id)
$f$;

-- Every property insert, whatever path writes it, keeps match_value: one
-- statement for each insert statement, and nothing at all when no driver
-- compares any of its keys.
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
DROP TRIGGER IF EXISTS match_value_keep ON public.property;
CREATE TRIGGER match_value_keep AFTER INSERT ON public.property
  REFERENCING NEW TABLE AS added FOR EACH STATEMENT EXECUTE FUNCTION public.match_value_keep();

-- A value of a component or system changed: look at it again, and at the
-- records that compared equal to the value it had. A newer reading of the same
-- value changes only seen_ts, and marks nothing.
CREATE OR REPLACE FUNCTION public.match_due_value() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  IF TG_OP = 'INSERT' THEN
    INSERT INTO public.match_due (component_id, system_id) VALUES (NEW.component_id, NEW.system_id);
  ELSE
    INSERT INTO public.match_due (component_id, system_id, field_key_id, said_value)
      VALUES (OLD.component_id, OLD.system_id, OLD.key_id, OLD.value);
  END IF;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_value ON public.match_value;
CREATE TRIGGER match_due_value AFTER INSERT OR DELETE ON public.match_value
  FOR EACH ROW EXECUTE FUNCTION public.match_due_value();
DROP TRIGGER IF EXISTS match_due_value_changed ON public.match_value;
CREATE TRIGGER match_due_value_changed AFTER UPDATE OF value ON public.match_value
  FOR EACH ROW WHEN (OLD.value IS DISTINCT FROM NEW.value) EXECUTE FUNCTION public.match_due_value();

-- A compared field of a record is new, or one a match line compares changed:
-- look at the record, and at what it is linked to, since that now carries
-- another value. A value kept only for a person to read marks nothing.
CREATE OR REPLACE FUNCTION public.match_due_field_added() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.match_due (service_id, key_id, value, component_id, system_id)
  SELECT DISTINCT a.service_id, a.key_id, a.value, r.downstream_component_id, r.downstream_system_id
  FROM added a LEFT JOIN public.manages_relationship r
    ON r.upstream_component_id = a.service_id AND r.key_id = a.key_id AND r.value = a.value AND r.ended_at IS NULL
  WHERE a.compared;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_field_added ON public.service_record_field;
CREATE TRIGGER match_due_field_added AFTER INSERT ON public.service_record_field
  REFERENCING NEW TABLE AS added FOR EACH STATEMENT EXECUTE FUNCTION public.match_due_field_added();

CREATE OR REPLACE FUNCTION public.match_due_field_changed() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.match_due (service_id, key_id, value, component_id, system_id, field_key_id, said_value)
  SELECT o.service_id, o.key_id, o.value, r.downstream_component_id, r.downstream_system_id, o.field_key_id, o.said_value
  FROM was o LEFT JOIN public.manages_relationship r
    ON r.upstream_component_id = o.service_id AND r.key_id = o.key_id AND r.value = o.value AND r.ended_at IS NULL
  WHERE o.compared AND o.property_type_id IN (SELECT id FROM public.match_key);
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_field_changed ON public.service_record_field;
CREATE TRIGGER match_due_field_changed AFTER UPDATE ON public.service_record_field
  REFERENCING OLD TABLE AS was FOR EACH STATEMENT EXECUTE FUNCTION public.match_due_field_changed();

-- A record went: it aged out, or its service or key went. Another record of
-- the same service that matched the same thing was shared with it, and
-- neither linked, so that one is looked at again and may link now. One
-- statement for each delete, read by the index of what records matched.
CREATE OR REPLACE FUNCTION public.match_due_record_gone() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.match_due (service_id, key_id, value)
  SELECT DISTINCT s.service_id, s.key_id, s.value
  FROM gone g JOIN public.service_record s ON s.service_id = g.service_id AND s.candidate_ids[1] = g.candidate_ids[1]
    AND s.outcome IN ('matched', 'shared')
  WHERE g.outcome IN ('matched', 'shared');
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_record_gone ON public.service_record;
CREATE TRIGGER match_due_record_gone AFTER DELETE ON public.service_record
  REFERENCING OLD TABLE AS gone FOR EACH STATEMENT EXECUTE FUNCTION public.match_due_record_gone();

-- A link made, ended or removed: its record is looked at, and so is what it
-- is linked to, which gained or lost the values the link carries.
CREATE OR REPLACE FUNCTION public.match_due_relationship() RETURNS trigger
LANGUAGE plpgsql AS $f$
DECLARE
    r public.manages_relationship;
BEGIN
  IF TG_OP = 'DELETE' THEN r := OLD; ELSE r := NEW; END IF;
  INSERT INTO public.match_due (service_id, key_id, value, component_id, system_id)
    VALUES (r.upstream_component_id, r.key_id, r.value, r.downstream_component_id, r.downstream_system_id);
  IF TG_OP <> 'INSERT' AND r.downstream_component_id IS NOT NULL THEN
    -- The component it managed may be a service whose record matched this
    -- one's upstream and was held back so as not to close a loop: its records
    -- are looked at again.
    INSERT INTO public.match_due (service_id) VALUES (r.downstream_component_id);
  END IF;
  IF TG_OP <> 'INSERT' THEN
    -- Nothing carries these values now, so the records that compared equal
    -- to them are looked at too.
    INSERT INTO public.match_due (field_key_id, said_value)
      SELECT f.field_key_id, f.said_value FROM public.service_record_field f
      WHERE f.service_id = r.upstream_component_id AND f.key_id = r.key_id AND f.value = r.value AND f.compared;
  END IF;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_relationship ON public.manages_relationship;
CREATE TRIGGER match_due_relationship AFTER INSERT OR DELETE OR UPDATE OF ended_at ON public.manages_relationship
  FOR EACH ROW EXECUTE FUNCTION public.match_due_relationship();

-- A component joined or left a system, or its primary system changed.
CREATE OR REPLACE FUNCTION public.match_due_member() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  IF TG_OP <> 'INSERT' THEN
    INSERT INTO public.match_due (component_id, system_id) VALUES (OLD.component_id, NULL), (NULL, OLD.system_id);
  END IF;
  IF TG_OP <> 'DELETE' THEN
    INSERT INTO public.match_due (component_id, system_id) VALUES (NEW.component_id, NULL), (NULL, NEW.system_id);
  END IF;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_member ON public.system_member;
CREATE TRIGGER match_due_member AFTER INSERT OR UPDATE OR DELETE ON public.system_member
  FOR EACH ROW EXECUTE FUNCTION public.match_due_member();

-- A component moved, or became another product: it and everything inside it
-- is somewhere else now, as something to match and as a service that matches.
CREATE OR REPLACE FUNCTION public.match_due_component() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.match_due (component_id, service_id)
  WITH RECURSIVE sub(id) AS (
    SELECT NEW.id
    UNION
    SELECT c.id FROM public.component c JOIN sub ON c.parent_id = sub.id
  )
  SELECT id, id FROM sub;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_component ON public.component;
CREATE TRIGGER match_due_component AFTER UPDATE OF location_id, parent_id, product_id ON public.component
  FOR EACH ROW WHEN (OLD.location_id IS DISTINCT FROM NEW.location_id OR OLD.parent_id IS DISTINCT FROM NEW.parent_id
    OR OLD.product_id IS DISTINCT FROM NEW.product_id)
  EXECUTE FUNCTION public.match_due_component();

-- A system moved: it, the systems inside it, and the components in any of
-- them that have no location of their own.
CREATE OR REPLACE FUNCTION public.match_due_system() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.match_due (system_id, component_id)
  WITH RECURSIVE sub(id) AS (
    SELECT NEW.id
    UNION
    SELECT s.id FROM public.system s JOIN sub ON s.parent_id = sub.id
  )
  SELECT id, NULL::uuid FROM sub
  UNION ALL
  SELECT NULL::uuid, m.component_id FROM public.system_member m JOIN sub ON sub.id = m.system_id;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_system ON public.system;
CREATE TRIGGER match_due_system AFTER UPDATE OF location_id, parent_id ON public.system
  FOR EACH ROW WHEN (OLD.location_id IS DISTINCT FROM NEW.location_id OR OLD.parent_id IS DISTINCT FROM NEW.parent_id)
  EXECUTE FUNCTION public.match_due_system();

-- A location moved under another: any service may now have more or less in
-- its scope.
CREATE OR REPLACE FUNCTION public.match_due_location() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.match_due DEFAULT VALUES;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_location ON public.location;
CREATE TRIGGER match_due_location AFTER UPDATE OF parent_id ON public.location
  FOR EACH ROW WHEN (OLD.parent_id IS DISTINCT FROM NEW.parent_id)
  EXECUTE FUNCTION public.match_due_location();

-- A driver says something else of its records, or a product has another
-- driver: every record of their services is looked at again.
CREATE OR REPLACE FUNCTION public.match_due_driver() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.match_due (service_id)
    SELECT c.id FROM public.component c JOIN public.product p ON p.id = c.product_id WHERE p.driver_id = NEW.id;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_driver ON public.driver;
CREATE TRIGGER match_due_driver AFTER UPDATE OF spec ON public.driver
  FOR EACH ROW WHEN ((OLD.spec -> 'provides') IS DISTINCT FROM (NEW.spec -> 'provides'))
  EXECUTE FUNCTION public.match_due_driver();

CREATE OR REPLACE FUNCTION public.match_due_product() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.match_due (service_id) SELECT c.id FROM public.component c WHERE c.product_id = NEW.id;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_product ON public.product;
CREATE TRIGGER match_due_product AFTER UPDATE OF driver_id ON public.product
  FOR EACH ROW WHEN (OLD.driver_id IS DISTINCT FROM NEW.driver_id)
  EXECUTE FUNCTION public.match_due_product();

-- migrate:down

DROP TRIGGER IF EXISTS match_due_product ON public.product;
DROP TRIGGER IF EXISTS match_due_driver ON public.driver;
DROP TRIGGER IF EXISTS match_due_location ON public.location;
DROP TRIGGER IF EXISTS match_due_system ON public.system;
DROP TRIGGER IF EXISTS match_due_component ON public.component;
DROP TRIGGER IF EXISTS match_due_member ON public.system_member;
DROP TRIGGER IF EXISTS match_due_relationship ON public.manages_relationship;
DROP TRIGGER IF EXISTS match_due_record_gone ON public.service_record;
DROP TRIGGER IF EXISTS match_value_keep ON public.property;
DROP TABLE IF EXISTS public.match_ended;
DROP TABLE IF EXISTS public.manages_match;
DROP TABLE IF EXISTS public.match_due;
DROP TABLE IF EXISTS public.service_record_field;
DROP TABLE IF EXISTS public.service_record;
DROP TABLE IF EXISTS public.match_value;
DROP TABLE IF EXISTS public.match_key;
DROP FUNCTION IF EXISTS public.match_due_product();
DROP FUNCTION IF EXISTS public.match_due_driver();
DROP FUNCTION IF EXISTS public.match_due_location();
DROP FUNCTION IF EXISTS public.match_due_system();
DROP FUNCTION IF EXISTS public.match_due_component();
DROP FUNCTION IF EXISTS public.match_due_member();
DROP FUNCTION IF EXISTS public.match_due_relationship();
DROP FUNCTION IF EXISTS public.match_due_record_gone();
DROP FUNCTION IF EXISTS public.match_due_field_changed();
DROP FUNCTION IF EXISTS public.match_due_field_added();
DROP FUNCTION IF EXISTS public.match_due_value();
DROP FUNCTION IF EXISTS public.match_value_keep();
DROP FUNCTION IF EXISTS public.location_within(uuid, uuid);
DROP FUNCTION IF EXISTS public.component_place(uuid);
DROP FUNCTION IF EXISTS public.component_chain_place(uuid);
DROP FUNCTION IF EXISTS public.system_place(uuid);
