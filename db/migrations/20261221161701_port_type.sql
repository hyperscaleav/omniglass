-- migrate:up

-- The port type catalog (#3808, the port model of #3804): what a component's
-- port can be, the physical side (RJ45, IEC outlet), and the protocols a port
-- of the type may carry (network, poe, ac_power). Boot seed only
-- (internal/connection/catalog.yaml): the table has no operator write path,
-- so the seed holds it to the shipped list and deletes a row that drops out
-- (relationship_type's reconcile-and-delete carve-out). A port itself is not
-- stored: it is a row of a poll its driver declares as ports. It carries no
-- label: a fixed key nobody names has none, and the console reads a port
-- type's label from the same catalog.
CREATE TABLE IF NOT EXISTS public.port_type (
    name text PRIMARY KEY,
    protocols text[] NOT NULL,
    CONSTRAINT port_type_protocols_check CHECK (cardinality(protocols) >= 1)
);

-- migrate:down

DROP TABLE IF EXISTS public.port_type;
