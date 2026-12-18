-- migrate:up

-- Component dependencies become relationships, and dependency proposals
-- become relationship proposals (#3634, Epic #3624). Each old row becomes one
-- new row with the same id, ends, instance (a power row's outlet, a path row's
-- port) and time made. A proposal's state takes the inbox's words: open is
-- waiting, accepted is approved and dismissed is rejected (#3754). A path dependency becomes a connection, and a signal
-- dependency's role becomes what it carries. The ids are kept because both
-- are uuidv7, and the audit rows that name a dependency then still name the
-- relationship it became.
--
-- The old tables are read and left as they are: the server still writes them.
-- So this may run again later, and only takes the rows it has not moved (a
-- moved one has history). A database where the old tables are gone is left
-- alone.
DO $$
DECLARE
    planned bigint;
    moved bigint;
BEGIN
    IF to_regclass('public.component_dependency') IS NOT NULL THEN
        LOCK TABLE public.component_dependency IN SHARE ROW EXCLUSIVE MODE;

        -- How each was made. A dependency has no column for that, but each
        -- write left an audit row in its own transaction, and the latest write
        -- is the one that put it where it is:
        --   proposal  the write was the accept of a proposal, which is decided
        --             at the very time of that audit row
        --   hand      any other write that names a person or their token
        --   seed      a write that names nobody, which only the seed makes
        -- One with no audit row is a proposal's when an accepted proposal has
        -- its exact shape, and otherwise reads as the seed's, the closest
        -- value there is for "nothing says a person made it".
        --
        -- A component runs on one host. One with several keeps the earliest
        -- (two made at the same moment go by id), and the others move as
        -- relationships that end now. So does a row whose place a live
        -- relationship already has, which only happens on a later run.
        CREATE TEMP TABLE moved_dependency ON COMMIT DROP AS
        SELECT d.id, d.type, d.upstream_id, d.instance, d.component_id, d.carries, d.created_at,
            CASE WHEN EXISTS (SELECT 1 FROM public.dependency_proposal p
                    WHERE p.state = 'accepted' AND p.component_id = d.component_id AND p.upstream_id = d.upstream_id
                        AND p.kind = d.kind AND coalesce(nullif(p.outlet, ''), nullif(p.port, '')) IS NOT DISTINCT FROM d.instance
                        AND (a.ts IS NULL OR p.decided_at = a.ts)) THEN 'proposal'
                WHEN a.by_person THEN 'hand'
                ELSE 'seed' END AS by,
            (d.kind = 'host' AND d.nth > 1) OR EXISTS (SELECT 1 FROM public.relationship r
                WHERE r.relationship_type = d.type AND r.downstream_id = d.component_id
                    AND (d.kind = 'host' OR (r.upstream_id = d.upstream_id AND r.downstream_instance IS NULL
                        AND r.upstream_instance IS NOT DISTINCT FROM d.instance))) AS ends_now
        FROM (
            SELECT *, coalesce(outlet, port) AS instance, signal AS carries,
                CASE kind WHEN 'path' THEN 'connection' ELSE kind END AS type,
                row_number() OVER (PARTITION BY component_id, kind ORDER BY created_at, id) AS nth
            FROM public.component_dependency
        ) d
        LEFT JOIN (
            SELECT DISTINCT ON (resource_id) resource_id, ts,
                (actor_user_id IS NOT NULL OR coalesce(actor_username, '') <> '') AS by_person
            FROM public.audit_log
            WHERE resource = 'component_dependency' AND verb IN ('create', 'update')
            ORDER BY resource_id, seq DESC
        ) a ON a.resource_id = d.id::text
        WHERE NOT EXISTS (SELECT 1 FROM public.relationship_history h WHERE h.relationship_id = d.id);

        INSERT INTO public.power_relationship (id, upstream_component_id, upstream_instance, downstream_component_id, by, created_at, ended_at)
        SELECT id, upstream_id, instance, component_id, by, created_at, CASE WHEN ends_now THEN greatest(now(), created_at) END
        FROM moved_dependency WHERE type = 'power';
        INSERT INTO public.connection_relationship (id, upstream_component_id, upstream_instance, downstream_component_id, by, created_at, ended_at)
        SELECT id, upstream_id, instance, component_id, by, created_at, CASE WHEN ends_now THEN greatest(now(), created_at) END
        FROM moved_dependency WHERE type = 'connection';
        INSERT INTO public.host_relationship (id, upstream_component_id, upstream_instance, downstream_component_id, by, created_at, ended_at)
        SELECT id, upstream_id, instance, component_id, by, created_at, CASE WHEN ends_now THEN greatest(now(), created_at) END
        FROM moved_dependency WHERE type = 'host';
        INSERT INTO public.signal_relationship (id, upstream_component_id, upstream_instance, downstream_component_id, carries, by, created_at, ended_at)
        SELECT id, upstream_id, instance, component_id, carries, by, created_at, CASE WHEN ends_now THEN greatest(now(), created_at) END
        FROM moved_dependency WHERE type = 'signal';

        -- The history trigger wrote a row for each, naming both ends, which is
        -- what a later delete reads their names from. It is dated when the
        -- dependency was made, not when this ran, and one that ends now gets
        -- its second row, dated now.
        UPDATE public.relationship_history h SET at = m.created_at, ended_at = NULL
        FROM moved_dependency m WHERE h.relationship_id = m.id AND h.change = 'created';
        INSERT INTO public.relationship_history (relationship_type, relationship_id, change, at,
            upstream_kind, upstream_id, upstream_name, upstream_instance,
            downstream_kind, downstream_id, downstream_name, downstream_instance, by, ended_at, extra)
        SELECT h.relationship_type, h.relationship_id, 'ended', greatest(now(), m.created_at),
            h.upstream_kind, h.upstream_id, h.upstream_name, h.upstream_instance,
            h.downstream_kind, h.downstream_id, h.downstream_name, h.downstream_instance, h.by, greatest(now(), m.created_at), h.extra
        FROM moved_dependency m
        JOIN public.relationship_history h ON h.relationship_id = m.id AND h.change = 'created'
        WHERE m.ends_now;

        SELECT count(*) INTO planned FROM moved_dependency;
        SELECT count(*) INTO moved FROM moved_dependency m
        JOIN public.relationship_history h ON h.relationship_id = m.id AND h.change = 'created'
            AND h.relationship_type = m.type AND h.at = m.created_at AND h.by = m.by
            AND h.upstream_id = m.upstream_id AND h.upstream_instance IS NOT DISTINCT FROM m.instance AND h.upstream_name <> ''
            AND h.downstream_id = m.component_id AND h.downstream_name <> '';
        IF moved <> planned THEN
            RAISE EXCEPTION 'moved % of % component dependencies into relationships; nothing was changed', moved, planned;
        END IF;
        DROP TABLE moved_dependency;
    END IF;

    IF to_regclass('public.dependency_proposal') IS NOT NULL THEN
        LOCK TABLE public.dependency_proposal IN SHARE ROW EXCLUSIVE MODE;
        -- The old kinds are power, host and path only, so no row here needs
        -- what a signal carries. On a later run a proposal already here, by its
        -- id or by its shape, stays as it is.
        INSERT INTO public.relationship_proposal (id, relationship_type, upstream_component_id, upstream_instance, downstream_component_id,
            source, evidence, state, proposed_at, observed_at, decided_at, decided_by)
        SELECT id, CASE kind WHEN 'path' THEN 'connection' ELSE kind END, upstream_id, coalesce(nullif(outlet, ''), nullif(port, '')), component_id,
            source, evidence, CASE state WHEN 'open' THEN 'waiting' WHEN 'accepted' THEN 'approved' ELSE 'rejected' END,
            proposed_at, observed_at, decided_at, decided_by
        FROM public.dependency_proposal
        ON CONFLICT DO NOTHING;
        SELECT count(*) INTO planned FROM public.dependency_proposal;
        SELECT count(*) INTO moved FROM public.dependency_proposal p
        JOIN public.relationship_proposal r ON r.relationship_type = CASE p.kind WHEN 'path' THEN 'connection' ELSE p.kind END
            AND r.upstream_component_id = p.upstream_id AND r.downstream_component_id = p.component_id AND r.downstream_instance IS NULL
            AND r.upstream_instance IS NOT DISTINCT FROM coalesce(nullif(p.outlet, ''), nullif(p.port, ''))
            AND r.proposed_at = p.proposed_at;
        IF moved <> planned THEN
            RAISE EXCEPTION 'moved % of % dependency proposals into relationship proposals; nothing was changed', moved, planned;
        END IF;
    END IF;
END $$;

-- The copies filled these tables in bulk. Without statistics, the first
-- recheck pass over them after an upgrade plans on empty tables.
ANALYZE public.power_relationship;
ANALYZE public.connection_relationship;
ANALYZE public.host_relationship;
ANALYZE public.signal_relationship;
ANALYZE public.relationship_proposal;
ANALYZE public.relationship_history;

-- migrate:down

-- The old tables still hold every row, so the copies go, with their history.
-- That includes the copy of a dependency removed since, whose audit row still
-- names it.
CREATE TEMP TABLE moved_back ON COMMIT DROP AS
SELECT r.id FROM (
    SELECT id FROM public.power_relationship UNION ALL SELECT id FROM public.connection_relationship
    UNION ALL SELECT id FROM public.host_relationship UNION ALL SELECT id FROM public.signal_relationship
) r
WHERE r.id IN (SELECT id FROM public.component_dependency)
    OR r.id::text IN (SELECT resource_id FROM public.audit_log WHERE resource = 'component_dependency');
DELETE FROM public.power_relationship WHERE id IN (SELECT id FROM moved_back);
DELETE FROM public.connection_relationship WHERE id IN (SELECT id FROM moved_back);
DELETE FROM public.host_relationship WHERE id IN (SELECT id FROM moved_back);
DELETE FROM public.signal_relationship WHERE id IN (SELECT id FROM moved_back);
DELETE FROM public.relationship_history WHERE relationship_id IN (SELECT id FROM moved_back);
DELETE FROM public.relationship_proposal WHERE id IN (SELECT id FROM public.dependency_proposal);
DROP TABLE moved_back;
