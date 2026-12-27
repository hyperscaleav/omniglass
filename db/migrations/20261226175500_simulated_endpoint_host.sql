-- migrate:up

-- A simulated address has one spelling (ADR-4076), which a new or edited
-- endpoint is held to. This gives the endpoints already stored the same one, and
-- the same address, port and path: [127.60.0.2]:22 and [::ffff:127.60.0.2]:22
-- become 127.60.0.2:22, and user@127.60.0.2:80 becomes 127.60.0.2:80. A path with
-- no port before it is given the port its transport dials.
WITH parts AS (
    SELECT e.id, coalesce(m[1], m[2], m[3]) AS host,
        coalesce(m[4], CASE WHEN m[5] IS NOT NULL THEN CASE e.transport WHEN 'http' THEN ':80' WHEN 'https' THEN ':443' END END) AS port,
        coalesce(m[5], '') AS rest
    FROM public.endpoint e
    CROSS JOIN LATERAL regexp_match(e.params ->> 'target',
        '^(?:[^/?#]*@)?(?:\[([0-9a-f:.]+)(?:%[^]]*)?\]|([0-9.]+)|([0-9a-f.]*:[0-9a-f.]*:[0-9a-f:.]*)(?:%[^/?#]*)?)(:[^/?#]*)?([/?#].*)?$', 'i') AS m
    WHERE m IS NOT NULL
), plain AS (
    SELECT id, port, rest, CASE WHEN pg_input_is_valid(host, 'inet') THEN regexp_replace(host(host::inet), '^::ffff:', '') END AS host
    FROM parts
), target AS (
    SELECT id, host || coalesce(port || rest, '') AS target
    FROM plain
    WHERE host LIKE '127.60.%'
)
UPDATE public.endpoint e
SET params = jsonb_set(e.params, '{target}', to_jsonb(target.target))
FROM target
WHERE target.id = e.id AND e.params ->> 'target' <> target.target;

-- Aiming an endpoint at a simulated address asks which components already use it
-- (ADR-4076). This finds them by the address, the target without its port, and
-- holds only the endpoints in the simulated block, 127.60.0.0/16. The condition
-- spells the address out so that a long target is never a key.
CREATE INDEX IF NOT EXISTS endpoint_sim_host_idx ON public.endpoint USING btree (split_part(params ->> 'target', ':', 1)) WHERE (params ->> 'target') ~ '^127\.60\.[0-9]{1,3}\.[0-9]{1,3}(:|$)';

-- migrate:down

-- The rewritten targets stay: they name the same addresses.
DROP INDEX IF EXISTS public.endpoint_sim_host_idx;
