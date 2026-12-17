-- migrate:up
-- #3739: the property lane's per-series index for a system owner, the twin of
-- property_series_idx on the component arc.
--
-- A service's page shows the newest value of each series it reported on a
-- system. The read finds one series' newest row: system, type, instance, lane
-- and observer by equality, then ts desc. The only system index was property_system_owner_idx
-- (property_type_id, system_id, id DESC), which has no instance and no ts, so
-- each lookup read the series' whole history: 5.8 seconds over 1.64 million
-- rows. This index answers it with a probe, in the order the observed lane
-- reads (ts desc, id desc), so a late sample (an older ts that arrived after a
-- newer one) never reads as the current value. The lane, the observer and the
-- endpoint (the source after its last slash) sit in the key so every equality
-- the read states is an index condition. ts and id come right after the series
-- columns so a range on ts (the prune's newer-row probe) walks the index in order,
-- and Postgres walks it for the first row instead of sorting a bitmap.
--
-- It costs one btree entry for each property row a system owns. A property is
-- stored only when its value changes, and a system owns few of them, so the
-- ingest lane pays little. property_system_owner_idx stays: it is not a
-- prefix of this one, and other reads order by id.
--
-- Deliberately NOT concurrently, for the reasons
-- 20260813100000_property_system_owner_index.sql gives (dbmate's transaction,
-- and no INVALID index left behind on a failed build).
CREATE INDEX IF NOT EXISTS property_system_series_idx
    ON public.property USING btree (system_id, property_type_id, instance, provenance, ts DESC, id DESC, observed_by_id, (regexp_replace(source, '^.*/'::text, ''::text)))
    WHERE (system_id IS NOT NULL);

-- migrate:down
DROP INDEX IF EXISTS public.property_system_series_idx;
