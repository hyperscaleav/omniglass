-- migrate:up
-- #3739: the property lane's per-series index for a system owner, the twin of
-- property_series_idx on the component arc.
--
-- A managing component's page shows the newest value of each series it reported on a
-- system, and the landing guard reads the same newest row of a series to see
-- whether a sample changes it. Both find one series' newest row: system, type,
-- instance, observer and endpoint (the source after its last slash) by
-- equality, then ts desc, id desc. The only system index was
-- property_system_owner_idx (property_type_id, system_id, id DESC), which has no
-- instance and no ts, so each lookup read the series' whole history: 5.8 seconds
-- over 1.64 million rows. This index answers it with a probe, in the order the
-- observed lane reads (ts desc, id desc), so a late sample (an older ts that
-- arrived after a newer one) never reads as the current value.
--
-- ts and id come right after the series columns so a range on ts (the prune's
-- newer-row probe) walks the index in order and needs no sort; the observer and
-- endpoint follow them as index conditions.
--
-- Partial on the observed lane and with no provenance in its key, as
-- property_source_series_idx is: only observed rows have an observer, and
-- both reads name the lane as a literal. A system owns few properties and
-- stores one only when its value changes, so the ingest lane pays little.
-- property_system_owner_idx stays: it is not a prefix of this one, and other
-- reads order by id.
--
-- Deliberately NOT concurrently, for the reasons
-- 20260813100000_property_system_owner_index.sql gives (dbmate's transaction,
-- and no INVALID index left behind on a failed build).
CREATE INDEX IF NOT EXISTS property_system_series_idx
    ON public.property USING btree (system_id, property_type_id, instance, ts DESC, id DESC, upstream_component_id, (regexp_replace(source, '^.*/'::text, ''::text)))
    WHERE (system_id IS NOT NULL) AND (provenance = 'observed'::text);

-- migrate:down
DROP INDEX IF EXISTS public.property_system_series_idx;
