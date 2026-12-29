-- migrate:up

-- A calc rule that reads another calc rule's output now runs again by the
-- clock (window_due_at), since a steady output lands nothing on it (#4268).
-- Rows an earlier release wrote have no such time, so a rule reading a steady
-- output would wait for that output to move. This makes each due once, now: the
-- tick works it out and that run sets its own next time. Derived state only.
UPDATE public.component_calc_rule_state st SET window_due_at = greatest(now(), st.computed_at + interval '1 second')
WHERE st.window_due_at IS NULL AND EXISTS (
  SELECT 1 FROM public.component_calc_rule_input i JOIN public.component_calc_rule w
    ON w.output_property_type_id = i.property_type_id OR w.output_metric_type_id = i.metric_type_id
  WHERE i.rule_id = st.rule_id AND i.fold IS NULL);

UPDATE public.system_calc_rule_state st SET window_due_at = greatest(now(), st.computed_at + interval '1 second')
WHERE st.window_due_at IS NULL AND EXISTS (
  SELECT 1 FROM public.system_calc_rule_input i JOIN public.component_calc_rule w
    ON w.output_property_type_id = i.property_type_id OR w.output_metric_type_id = i.metric_type_id
  WHERE i.rule_id = st.rule_id AND i.fold IS NULL);

-- migrate:down
