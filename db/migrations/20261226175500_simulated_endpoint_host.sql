-- migrate:up

-- A simulated address has one spelling (ADR-4076), which a new or edited
-- endpoint is held to. This gives the endpoints already stored the same one:
-- [127.60.0.2]:22 and [::ffff:127.60.0.2]:22 become 127.60.0.2:22.
WITH parts AS (
    SELECT e.id, coalesce(m[1], m[3]) AS host, coalesce(m[2], '') AS port
    FROM public.endpoint e
    CROSS JOIN LATERAL regexp_match(e.params ->> 'target',
        '^(?:\[([0-9a-f:.]+)\](:[0-9]*)?|([0-9a-f.]*:[0-9a-f.]*:[0-9a-f:.]*))$', 'i') AS m
    WHERE m IS NOT NULL
), plain AS (
    SELECT id, port, CASE WHEN pg_input_is_valid(host, 'inet') THEN regexp_replace(host(host::inet), '^::ffff:', '') END AS host
    FROM parts
)
UPDATE public.endpoint e
SET params = jsonb_set(e.params, '{target}', to_jsonb(plain.host || plain.port))
FROM plain
WHERE plain.id = e.id AND plain.host LIKE '127.60.%';

-- Aiming an endpoint at a simulated address asks which components already use it
-- (ADR-4076). This finds them by the address, the target without its port, and
-- holds only the endpoints in the simulated block, 127.60.0.0/16. The condition
-- spells the address out so that a long target is never a key.
CREATE INDEX IF NOT EXISTS endpoint_sim_host_idx ON public.endpoint USING btree (split_part(params ->> 'target', ':', 1)) WHERE (params ->> 'target') ~ '^127\.60\.[0-9]{1,3}\.[0-9]{1,3}(:|$)';

-- migrate:down

-- The rewritten targets stay: they name the same addresses.
DROP INDEX IF EXISTS public.endpoint_sim_host_idx;
