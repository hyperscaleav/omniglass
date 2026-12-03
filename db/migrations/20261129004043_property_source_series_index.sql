-- migrate:up
-- #2884 (ADR-2877 point 1): an observed value's observer is its source, and
-- the property lane keys an observed series on it, as metric_series_key does
-- on the metric lane. The transition guard reads one series' newest row
-- (component, type, instance, source by equality, then ts desc), and the
-- owner-level read walks the (source, instance) pairs of one key on one
-- owner and probes each one's newest row. property_series_idx (component,
-- type, instance, ts desc) answers neither once two observers share an
-- instance: it would read the instance's rows newest first until one of the
-- right source turns up. This index answers both with a probe.
--
-- property_series_idx stays: a read naming an instance and not its source
-- (the reachability panel's, a rule's newest-sample check) wants the
-- instance's rows newest first across its sources, which this index cannot
-- give without a sort. The source leads the instance here so that it never
-- matches such a read as well as property_series_idx does: an index on
-- (component, type, instance, source, ts) ties with it on the instance's
-- equality and would be picked with a sort of the instance's whole history.
-- Partial on component_id like it, so a system, location or outpost owned
-- sample never touches it, and on observed rows, the only ones keyed on
-- their observer: a read with no provenance (a rule's newest-sample check)
-- cannot reach for it, so on PostgreSQL 18, whose skip scan lets an index
-- serve a missing middle column, it never ties with property_series_idx.
--
-- Deliberately NOT concurrently, for the reasons
-- 20260813100000_property_system_owner_index.sql gives (dbmate's
-- transaction, and no INVALID index left behind on a failed build).
CREATE INDEX IF NOT EXISTS property_source_series_idx
    ON public.property USING btree (component_id, property_type_id, source, instance, ts DESC)
    WHERE (component_id IS NOT NULL) AND (provenance = 'observed'::text);

-- migrate:down
DROP INDEX IF EXISTS public.property_source_series_idx;
