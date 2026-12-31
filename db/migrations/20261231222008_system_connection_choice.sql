-- migrate:up

-- What one system decided about a connection its standard declares (#3809):
-- another port, or that it is not wired there. It is keyed by the line, not by
-- a connection, so it holds through a refill. A port left null follows the
-- standard. A line that is withdrawn, or a system that is deleted, takes its
-- choice with it.
CREATE TABLE IF NOT EXISTS public.system_connection_choice (
    system_id uuid NOT NULL REFERENCES public.system(id) ON DELETE CASCADE,
    standard_connection_id uuid NOT NULL REFERENCES public.standard_connection(id) ON DELETE CASCADE,
    not_wired boolean DEFAULT false NOT NULL,
    from_port text,
    to_port text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    PRIMARY KEY (system_id, standard_connection_id),
    CONSTRAINT system_connection_choice_says_check CHECK (not_wired = (from_port IS NULL AND to_port IS NULL)),
    CONSTRAINT system_connection_choice_from_port_check CHECK (char_length(from_port) BETWEEN 1 AND 64),
    CONSTRAINT system_connection_choice_to_port_check CHECK (char_length(to_port) BETWEEN 1 AND 64)
);
CREATE INDEX IF NOT EXISTS system_connection_choice_line_idx ON public.system_connection_choice (standard_connection_id);

-- migrate:down

DROP TABLE IF EXISTS public.system_connection_choice;
