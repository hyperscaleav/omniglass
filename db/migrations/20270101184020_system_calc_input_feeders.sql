-- migrate:up

-- The components that last gave each input of a calc rule its value, by input name
-- (#4546). An input with no value, fed by a component the system no longer reads, was
-- removed. Kept for a system's rules only. Null is not known.
ALTER TABLE public.component_calc_rule_state ADD COLUMN IF NOT EXISTS fed_by jsonb;
ALTER TABLE public.system_calc_rule_state ADD COLUMN IF NOT EXISTS fed_by jsonb;

-- A row from before this knows who gave its value only from what is there now: the
-- components in the system's slots that hold a value of the input, quiet or not.
UPDATE public.system_calc_rule_state st SET fed_by = f.fed_by
FROM (
    SELECT rule_id, system_id, jsonb_object_agg(name, components) AS fed_by
    FROM (
        SELECT i.rule_id, s.id AS system_id,
            coalesce(mt.name, pt.name) || CASE WHEN i.instance = '' THEN '' ELSE '[' || i.instance || ']' END AS name,
            jsonb_agg(DISTINCT m.upstream_component_id) AS components
        FROM public.system_calc_rule_input i
        LEFT JOIN public.metric_type mt ON mt.id = i.metric_type_id
        LEFT JOIN public.property_type pt ON pt.id = i.property_type_id
        JOIN public.system_calc_rule_state have ON have.rule_id = i.rule_id
        JOIN public.system s ON s.id = have.system_id
        JOIN public.slot_fill f ON f.system_id = s.id
        JOIN public.membership_relationship m ON m.id = f.membership_relationship_id
        JOIN public.system_slot sl ON sl.id = f.slot_id
            AND ((sl.owner_kind = 'standard' AND sl.standard_id = s.standard_id)
                OR (sl.owner_kind = 'system' AND sl.system_id = s.id))
        WHERE EXISTS (SELECT 1 FROM public.metric_series x
                WHERE x.component_id = m.upstream_component_id AND x.metric_type_id = i.metric_type_id
                    AND (i.instance = '' OR x.instance = i.instance) AND x.provenance IN ('observed', 'calculated'))
            OR EXISTS (SELECT 1 FROM public.property x
                WHERE x.component_id = m.upstream_component_id AND x.property_type_id = i.property_type_id
                    AND (i.instance = '' OR x.instance = i.instance) AND x.provenance IN ('observed', 'calculated'))
        GROUP BY i.rule_id, s.id, 3
    ) per_input
    GROUP BY rule_id, system_id
) f
WHERE st.rule_id = f.rule_id AND st.system_id = f.system_id AND st.fed_by IS NULL;

-- migrate:down

ALTER TABLE public.system_calc_rule_state DROP COLUMN IF EXISTS fed_by;
ALTER TABLE public.component_calc_rule_state DROP COLUMN IF EXISTS fed_by;
