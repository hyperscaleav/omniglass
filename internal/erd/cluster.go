package erd

// Subsystems is the table-to-subsystem map: the reading order of the ERD and the
// grouping that keeps a 40-plus-table diagram legible. It is hand-maintained on
// purpose; a table left out of it renders in the "unclustered" container and
// trips the ERD drift gate, which is the prompt to add it here. Every table in
// the live schema must be named here (the integration test enforces it).
var Subsystems = []Cluster{
	{Name: "identity", Tables: []string{
		"users", "person", "machine", "user_grant", "user_group",
		"user_group_member", "user_group_idp_mapping", "impersonation_session",
		"role", "system_slot", "slot_fill",
		"system_slot_type", "system_slot_product", "system_slot_standard", "standard_connection",
		"slot_choice", "choice_alternate",
		// A system's own value of a slot declaration over its standard's
		// (#3206): the expected input this room's slot shows.
		"system_slot_override",
	}},
	{Name: "fleet", Tables: []string{
		"location", "location_type", "location_type_property", "location_type_metric",
		"system",
		// The hours a place is in service (#4172): the catalog and where each
		// entry is assigned.
		"schedule", "service_hours",
		"component", "component_dependency",
		// Connections (#3752): one cable or link between two components, what it
		// carries, who relies on it, and the derived table the alarm and polling
		// reads walk.
		"connection_relationship", "connection_relationship_protocol", "connection_claim", "connection_edge",
		// What one system decided about a connection its standard declares (#3809).
		"system_connection_choice",
		// A connection a switch says is there, until someone decides it in
		// Approvals, and what they decided (#4167).
		"connection_proposal",
		"endpoint", "endpoint_live",
		// A component that only pushes its values (#3633): when it last
		// pushed, and since when the server has waited to hear from it.
		"component_push_live", "pushed_component_watch",
	}},
	{Name: "catalog", Tables: []string{
		"vendor", "product", "product_property", "product_metric",
		"component_type", "system_type", "driver", "standard", "standard_property", "standard_metric",
		// catalog_shadow holds an operator's version of a shipped catalog row
		// (#655, ADR-0095). It sits with the catalog because component_type is
		// its first adopter, though it is catalog-agnostic by design and the
		// other catalogs carrying `official` join it here as they adopt.
		"catalog_shadow",
		// A dashboard (#1829) is a shared row an admin or an agent writes and
		// nothing in the fleet points at.
		"dashboard",
	}},
	{Name: "telemetry", Tables: []string{
		"property_type", "metric_type", "metric", "metric_series", "metric_declared", "metric_trend", "metric_trend_dirty", "metric_trend_mark", "metric_block", "metric_block_mark", "property",
		// The property time-in-state rollup (#3169), the trend tier's twin.
		"property_state_trend", "property_state_trend_dirty", "property_state_trend_end", "property_state_trend_mark",
		"event_type", "event", "log_line", "alarm", "alarm_snooze", "severity_level", "component_event_rule", "component_event_rule_state", "component_event_rule_live", "component_event_due", "evaluation_partition_pass", "health_recompute_due", "location_health_recount_due", "alarm_root_recheck_due", "correlation_rule", "past_correlation_rule", "correlation_rule_version", "correlation_link", "related_candidate", "related_state",
		// Each change to an owner's health, kept for as long as the owner exists
		// (#4170).
		"health_transition",
		// The switch to health from alarms alone (#3656): one row, kept only on
		// an install upgraded from health worked out from slots.
		"system_health_switch",
		"component_event_rule_firing", "component_event_rule_binding", "component_event_rule_variable_read", "rule_reconcile_mark", "calc_fold_dirty", "value_lost",
		// Calc rules by tier (#3256): each catalog with its inputs, pending
		// marks, state, kept fold hours, bindings and variable reads.
		"component_calc_rule", "component_calc_rule_input", "component_calc_rule_pending", "component_calc_rule_state", "component_calc_rule_fold_hour",
		"component_calc_rule_binding", "component_calc_rule_variable_read",
		"system_calc_rule", "system_calc_rule_input", "system_calc_rule_pending", "system_calc_rule_state", "system_calc_rule_fold_hour",
		"system_calc_rule_binding", "system_calc_rule_variable_read",
		// A system event rule over a standard's slots (#3200, #3224): the rule, the keys it
		// reads, each binding's pending streak, the systems due an
		// evaluation, and the slots and members a system alarm names.
		"system_event_rule", "system_event_rule_read", "system_event_rule_state", "system_event_rule_due", "system_event_rule_change", "system_event_rule_binding", "system_event_rule_firing", "system_event_rule_variable_read", "alarm_slot",
		"command_type", "command", "command_hold",
		// The outbound notification lane (#618): what a message says.
		"notification_type", "notification_target", "action_rule", "action_rule_target", "action_rule_opt_out", "notification",
		// telemetry_receipt is each ingest batch that landed (#311,
		// ADR-0311), held to a horizon: what makes a redelivered batch land
		// once.
		"telemetry_receipt",
		// reserved_key mirrors the keys writerclass reserves (#1447), which
		// the signal catalogs' search path reads.
		"reserved_key",
	}},
	{Name: "collection", Tables: []string{
		"outpost", "outpost_binding", "task", "outpost_log",
		// platform_server maps a server's identity to the platform component
		// its own measures land on (#1627), as an outpost's row does an outpost's.
		"platform_server",
		// lease is who runs each of the clock's jobs (#3301, ADR-0419): one row per
		// job, judged by the database clock, the epoch the fencing token.
		"lease",
		// sim_impairment is what an operator broke on a simulated device (#889),
		// applied by the simulator beside its outpost.
		"sim_impairment",
		// sim_meeting is a meeting a person started in a simulated room (#4301).
		"sim_meeting",
		// The webhook transport (#1024): a webhook endpoint's token binding,
		// and the inbox of senders no endpoint claims.
		"webhook_token", "unclaimed_source",
		// The relationship model (#3632, Epic #3624): the type catalog, one
		// table per type (a component managing a system or another component
		// on a record, which values arrive and commands go through, and a
		// booking service scheduling a system), when each managed record was
		// last reported, the records no relationship names (#3633), and the
		// history every relationship write leaves.
		"relationship_type", "manages_relationship", "manages_relationship_live", "schedules_relationship", "membership_relationship", "unmatched_record", "record_value_move", "relationship_history",
		// The port type catalog (#3808): what a component's port can be and
		// the protocols it may carry. A port itself is a row of a table read.
		"port_type",
		// The connection catalog (#3752): the kinds of connection, what each is
		// made of and the protocols it carries.
		"connection_medium", "connection_protocol", "connection_kind", "connection_kind_protocol",
		// Whether each record a service has named is still in its list (#3633):
		// what was last written for each owner and service, the services whose
		// records can go missing with time, and when that pass last ran.
		"record_presence_state", "record_presence_watch", "record_presence_pass",
		// A driver's match (#3760): the fields drivers compare, their values on
		// components and systems, each record a service reported with the same
		// fields and what was found for it, and what to look at again.
		"match_key", "match_value", "service_record", "service_record_field", "match_due", "manages_match", "match_ended",
		// An approvals inbox item a person rejected, kept until what the
		// match found changes (#3761).
		"approval_rejection",
		// table_read and table_instance are which rows each table a task
		// reads last saw (#2886, ADR-2877): a table row is live while the
		// latest complete read of its table saw it.
		// deleted_endpoint_instance keeps the instances a deleted endpoint
		// read until retention drops their series (#2903).
		"table_read", "table_instance", "deleted_endpoint_instance",
		// property_observed is when each property series last observed its
		// value (#3091), what a property's observed_at reads, since the
		// series' own row says only when the value last changed.
		"property_observed",
	}},
	{Name: "config", Tables: []string{
		"setting_binding", "variable",
		// label_rule is the global tier of the label rules (#682, ADR-0098),
		// one row per labelled entity kind. It sits with config rather than
		// with the fleet it labels: it is platform-wide policy an operator
		// tunes, not a row any entity points at.
		"label_rule",
		"secret", "secret_type", "credential",
		// oauth_client is an MCP client that registered itself and
		// oauth_code its code between consent and exchange (#2048); a
		// token it earns is a credential row linked to the client, which
		// oauth_refresh renews (#2073).
		"oauth_client", "oauth_code", "oauth_refresh", "oidc_state",
		// assistant_conversation is a person's stored omnibot conversation
		// and assistant_message its transcript (#2113), read by their owner
		// alone.
		"assistant_conversation", "assistant_message",
		// lab_mark is the one row omniglass lab writes into its own database
		// (#1195), so a lab and a real deployment refuse each other's.
		"lab_mark",
		// bus_ca is the one certificate authority that encrypts the bus
		// (#1250).
		"bus_ca",
	}},
	{Name: "content", Tables: []string{
		"blob", "file", "tag", "tag_binding",
	}},
	{Name: "audit", Tables: []string{
		"audit_log",
		// retired_sample keeps, for audit, each row the one-writer ruling
		// retired from the sample tables (ADR-1100); no read serves it.
		"retired_sample",
	}},
}
