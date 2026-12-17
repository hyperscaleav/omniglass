-- migrate:up

-- Whether every relationship of a type must name what on the upstream it is on
-- (#3634, Epic #3624). Power always comes from an outlet, a port or an output.
-- A connection through a gateway, or a program on a server, names nothing. The
-- boot seed writes the value for every type on the next start.
ALTER TABLE public.relationship_type ADD COLUMN IF NOT EXISTS upstream_instance_required boolean DEFAULT false NOT NULL;

-- migrate:down

ALTER TABLE public.relationship_type DROP COLUMN IF EXISTS upstream_instance_required;
