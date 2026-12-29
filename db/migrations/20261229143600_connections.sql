-- migrate:up

-- Connections (#3752, Epic #3624, design #3779). A connection is a cable or a
-- link between two components, from an output on one to an input on the other.
-- Its kind (HDMI cable, power cord) sets what it is made of and what it
-- carries. These are the tables only: the migration after this one moves
-- today's power, network and signal links in.

-- The catalogs. Boot seed (internal/connection/catalog.yaml) writes them on
-- every start. Like port_type, none carries a label: nobody edits these rows,
-- and a label is read from the same catalog in the code.
CREATE TABLE IF NOT EXISTS public.connection_medium (
    name text PRIMARY KEY
);

CREATE TABLE IF NOT EXISTS public.connection_protocol (
    name text PRIMARY KEY
);

-- reached_through: whether the component on the "to" end is really reached
-- through the one on the "from" end, so an outpost stops polling it while the
-- other does not answer. A new connection of the kind starts with this value.
CREATE TABLE IF NOT EXISTS public.connection_kind (
    name text PRIMARY KEY,
    medium text NOT NULL REFERENCES public.connection_medium(name),
    reached_through boolean DEFAULT false NOT NULL
);

-- What a kind carries. direction is which way it flows along the cable, for
-- people. provider is the end the other one depends on for it, or none when
-- the cable only carries it.
CREATE TABLE IF NOT EXISTS public.connection_kind_protocol (
    kind text NOT NULL REFERENCES public.connection_kind(name) ON DELETE CASCADE,
    protocol text NOT NULL REFERENCES public.connection_protocol(name),
    direction text NOT NULL,
    provider text NOT NULL,
    PRIMARY KEY (kind, protocol),
    CONSTRAINT connection_kind_protocol_direction_check CHECK (direction IN ('forward', 'reverse', 'both')),
    CONSTRAINT connection_kind_protocol_provider_check CHECK (provider IN ('from', 'to', 'none'))
);

-- One connection. A port is null while nobody has said which one it is.
-- Ending a connection keeps its row, so a move is one row that ended and one
-- that began.
CREATE TABLE IF NOT EXISTS public.connection_relationship (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    from_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    from_port text,
    to_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    to_port text,
    kind text NOT NULL REFERENCES public.connection_kind(name),
    medium text NOT NULL REFERENCES public.connection_medium(name),
    reached_through boolean NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    CONSTRAINT connection_relationship_not_itself_check CHECK (from_component_id <> to_component_id),
    CONSTRAINT connection_relationship_from_port_check CHECK (char_length(from_port) BETWEEN 1 AND 64),
    CONSTRAINT connection_relationship_to_port_check CHECK (char_length(to_port) BETWEEN 1 AND 64),
    CONSTRAINT connection_relationship_ended_check CHECK (ended_at >= created_at)
);

-- An input port takes one cable at a time.
CREATE UNIQUE INDEX IF NOT EXISTS connection_relationship_input_key
    ON public.connection_relationship (to_component_id, to_port) WHERE ended_at IS NULL AND to_port IS NOT NULL;
-- A component's connections, live or not (its delete takes them all).
CREATE INDEX IF NOT EXISTS connection_relationship_to_idx ON public.connection_relationship (to_component_id);
CREATE INDEX IF NOT EXISTS connection_relationship_from_idx ON public.connection_relationship (from_component_id);

-- What one connection carries, copied from its kind when it is made, so a
-- later change to the kind changes no cable already in place.
CREATE TABLE IF NOT EXISTS public.connection_relationship_protocol (
    connection_id uuid NOT NULL REFERENCES public.connection_relationship(id) ON DELETE CASCADE,
    protocol text NOT NULL REFERENCES public.connection_protocol(name),
    direction text NOT NULL,
    provider text NOT NULL,
    PRIMARY KEY (connection_id, protocol),
    CONSTRAINT connection_relationship_protocol_direction_check CHECK (direction IN ('forward', 'reverse', 'both')),
    CONSTRAINT connection_relationship_protocol_provider_check CHECK (provider IN ('from', 'to', 'none'))
);

-- Who relies on a live connection: a person who entered it, a proposal
-- someone accepted, or the move from the old table. Ending the connection
-- removes its claims.
CREATE TABLE IF NOT EXISTS public.connection_claim (
    connection_id uuid NOT NULL REFERENCES public.connection_relationship(id) ON DELETE CASCADE,
    source text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    PRIMARY KEY (connection_id, source),
    CONSTRAINT connection_claim_source_check CHECK (source IN ('hand', 'proposal', 'backfill'))
);

-- Which component depends on which: the one table the alarm and polling reads
-- walk. It is worked out from the tables above and written with them: one row
-- for each protocol of a live connection that has a provider. A host link
-- (component_dependency) is copied in as the protocol host, so no reader joins
-- two tables. A connection that carries two protocols has two rows, so a read
-- that wants pairs asks for distinct ones.
CREATE TABLE IF NOT EXISTS public.connection_edge (
    connection_id uuid REFERENCES public.connection_relationship(id) ON DELETE CASCADE,
    host_dependency_id uuid REFERENCES public.component_dependency(id) ON DELETE CASCADE,
    protocol text NOT NULL REFERENCES public.connection_protocol(name),
    provider_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    provider_port text,
    dependent_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    dependent_port text,
    reached_through boolean NOT NULL,
    CONSTRAINT connection_edge_source_check CHECK (num_nonnulls(connection_id, host_dependency_id) = 1),
    CONSTRAINT connection_edge_not_itself_check CHECK (provider_component_id <> dependent_component_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS connection_edge_connection_key
    ON public.connection_edge (connection_id, protocol) WHERE connection_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS connection_edge_host_key
    ON public.connection_edge (host_dependency_id) WHERE host_dependency_id IS NOT NULL;
-- With no input port named, a pair has one live row for each protocol.
CREATE UNIQUE INDEX IF NOT EXISTS connection_edge_no_port_key
    ON public.connection_edge (dependent_component_id, provider_component_id, protocol) WHERE dependent_port IS NULL;
-- The walks down from what provides and up from what depends.
CREATE INDEX IF NOT EXISTS connection_edge_provider_idx ON public.connection_edge (provider_component_id, protocol);
CREATE INDEX IF NOT EXISTS connection_edge_dependent_idx ON public.connection_edge (dependent_component_id, protocol);

-- When a component stops depending on another, the open alarms below it must
-- be checked again (#3663). The marks were written off component_dependency.
-- They are written off this table now, by a trigger, so no way of losing a
-- row (an end, a move, a component's delete) can miss one.
CREATE OR REPLACE FUNCTION public.connection_edge_recheck_mark() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.alarm_root_recheck_due (component_id) VALUES (OLD.dependent_component_id);
  RETURN NULL;
END
$f$;

DROP TRIGGER IF EXISTS connection_edge_recheck_delete ON public.connection_edge;
CREATE TRIGGER connection_edge_recheck_delete AFTER DELETE ON public.connection_edge
  FOR EACH ROW EXECUTE FUNCTION public.connection_edge_recheck_mark();
DROP TRIGGER IF EXISTS connection_edge_recheck_update ON public.connection_edge;
CREATE TRIGGER connection_edge_recheck_update AFTER UPDATE ON public.connection_edge
  FOR EACH ROW EXECUTE FUNCTION public.connection_edge_recheck_mark();

DROP TRIGGER IF EXISTS alarm_root_recheck_update ON public.component_dependency;
DROP TRIGGER IF EXISTS alarm_root_recheck_delete ON public.component_dependency;
DROP FUNCTION IF EXISTS public.alarm_root_recheck_mark();

-- migrate:down

CREATE OR REPLACE FUNCTION public.alarm_root_recheck_mark() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.alarm_root_recheck_due (component_id) VALUES (OLD.component_id);
  RETURN NULL;
END
$f$;

DROP TRIGGER IF EXISTS alarm_root_recheck_delete ON public.component_dependency;
CREATE TRIGGER alarm_root_recheck_delete AFTER DELETE ON public.component_dependency
  FOR EACH ROW EXECUTE FUNCTION public.alarm_root_recheck_mark();
DROP TRIGGER IF EXISTS alarm_root_recheck_update ON public.component_dependency;
CREATE TRIGGER alarm_root_recheck_update AFTER UPDATE OF upstream_id, kind, port, outlet ON public.component_dependency
  FOR EACH ROW EXECUTE FUNCTION public.alarm_root_recheck_mark();

DROP TABLE IF EXISTS public.connection_edge;
DROP FUNCTION IF EXISTS public.connection_edge_recheck_mark();
DROP TABLE IF EXISTS public.connection_claim;
DROP TABLE IF EXISTS public.connection_relationship_protocol;
DROP TABLE IF EXISTS public.connection_relationship;
DROP TABLE IF EXISTS public.connection_kind_protocol;
DROP TABLE IF EXISTS public.connection_kind;
DROP TABLE IF EXISTS public.connection_protocol;
DROP TABLE IF EXISTS public.connection_medium;
