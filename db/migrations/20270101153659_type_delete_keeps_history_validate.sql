-- migrate:up

-- The second half of 20270101153656 (#4550): each key is checked against the rows.
ALTER TABLE public.metric_series VALIDATE CONSTRAINT metric_series_metric_type_id_fkey;
ALTER TABLE public.property VALIDATE CONSTRAINT property_property_type_id_fkey;
ALTER TABLE public.property_state_trend VALIDATE CONSTRAINT property_state_trend_property_type_id_fkey;
ALTER TABLE public.service_record_field VALIDATE CONSTRAINT service_record_field_metric_type_id_fkey;
ALTER TABLE public.service_record_field VALIDATE CONSTRAINT service_record_field_property_type_id_fkey;
ALTER TABLE public.service_record VALIDATE CONSTRAINT service_record_key_id_fkey;

-- migrate:down
