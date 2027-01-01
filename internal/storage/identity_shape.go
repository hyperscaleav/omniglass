package storage

import (
	"encoding/json"
	"sort"
)

// Identity across the platform is three things:
//
//	id            a uuid. immutable, the primary key and every foreign key target.
//	name          the human-readable machine identifier, what a URL, a CLI argument,
//	              and a topic carry. renameable.
//	label  an optional friendly string a human reads.
//
// The columns have always been called this. An earlier pass renamed the console's
// words instead and briefly called the identifier a "key", which is why some history
// reads that way.
//
// Every exception is declared here, with its reason, because an exception nobody
// wrote down is indistinguishable from an oversight. This is the single source: the
// guard in identity_shape_test.go checks it against the live schema, and identitygen
// renders it into the docs, so the prose cannot drift from the code the way a
// hand-written table would.

// IdentityShape names how a table is identified.
type IdentityShape string

const (
	// ShapeKeyBearing: an operator types its name, on the entity name rule
	// (^[a-z0-9][a-z0-9-]*$), enforced by ValidateName.
	ShapeKeyBearing IdentityShape = "key-bearing"

	// ShapeKeyspace: an operator types its name, on the same one kebab rule as
	// every other name (the dotted path rule retired with the one-name-rule
	// collapse, #586). The shape survives as a declaration of what the name is
	// for: fleet-wide vocabulary a telemetry record is typed by (icmp-rtt-avg),
	// where an entity name addresses one row under a parent.
	ShapeKeyspace IdentityShape = "keyspace"

	// ShapeHumanNotAKey: it carries a human-readable identifier that is NOT a name in
	// the triad sense and must never acquire the name rule. Each looks name-shaped
	// from a distance: a username, a filename, a content hash.
	ShapeHumanNotAKey IdentityShape = "human identifier, not a name"

	// ShapeIDOnly: nobody names it, so it is addressed by uuid. A join row and a
	// telemetry row: an operator names the component, not the metric.
	ShapeIDOnly IdentityShape = "id only"

	// ShapeFixedKey: nobody names it AND there is no uuid either, because the
	// primary key is one of a closed vocabulary the PLATFORM declares and a
	// CHECK (or the boot seed's reconcile) enforces. An operator neither types a new key nor addresses a row
	// by a surrogate: the key set is the schema.
	//
	// It is not ShapeIDOnly, which promises a uuid this table does not have,
	// and a generated reference publishes that promise. It is not
	// ShapeHumanNotAKey either: that shape is for an identifier a human
	// AUTHORS on its own rule (a username, a filename, a hash), and nobody
	// authors these.
	ShapeFixedKey IdentityShape = "fixed key, declared by the platform"
)

// TableIdentity is one table's declared shape and, where the shape alone does not
// explain it, the reason.
type TableIdentity struct {
	Shape  IdentityShape `json:"shape"`
	Reason string        `json:"reason,omitempty"`

	// NoLabel is why a table an operator NAMES carries no label, and it is the
	// half of the triad this declaration used to leave unsaid.
	//
	// A shape says what the identifier is. It said nothing about the friendly
	// string beside it, so four key-bearing tables (tag, variable, secret,
	// interface) went without one and nothing noticed until an operator had
	// nowhere to type the words they would actually say (#613). Every
	// name-bearing table is now expected to carry a label, and a table that does
	// not says so here, with its reason, exactly as the name exemptions in
	// KeyProvedElsewhere do.
	//
	// Empty means "carries one", and the guard checks that against the live
	// schema BOTH ways: a declared label that the schema lacks fails, and a
	// reason on a table that has the column fails as stale. A table nobody names
	// (ShapeIDOnly, ShapeFixedKey) is outside the rule and leaves this empty:
	// there is no name for an unset label to fall back to, so a label on one is
	// a defect of its own and the guard says so.
	NoLabel string `json:"no_label,omitempty"`
}

// NameBearing reports whether an operator (or, for the human-identifier shapes, a
// human of some kind) names a row of this table. It is what decides whether the
// label expectation applies: a label is the string an operator reads INSTEAD of
// the name, so a table with no name has nothing to render when it is unset.
func (s IdentityShape) NameBearing() bool {
	switch s {
	case ShapeKeyBearing, ShapeKeyspace, ShapeHumanNotAKey:
		return true
	}
	return false
}

// LabelledTables is every table declared to carry a label, sorted. It is the one
// list, read by the schema guard (label_column_migration_test.go) and by the
// unset-label sweep (label_unset_test.go), so a table gaining a label is
// declared once rather than added to three lists and forgotten in a fourth.
func LabelledTables() []string {
	out := make([]string, 0, len(IdentityShapes))
	for table, id := range IdentityShapes {
		if id.Shape.NameBearing() && id.NoLabel == "" {
			out = append(out, table)
		}
	}
	sort.Strings(out)
	return out
}

// IdentityShapes is every table in the schema, by shape. The guard fails on a table
// that is missing from it, so it stays complete by construction, and ValidateName
// reads it to pick the rule, so the declaration is load-bearing and not a comment.
var IdentityShapes = map[string]TableIdentity{
	// Key-bearing. The shape is the whole explanation.
	"component": {Shape: ShapeKeyBearing},
	"driver":    {Shape: ShapeKeyBearing}, "endpoint": {Shape: ShapeKeyBearing},
	"location":      {Shape: ShapeKeyBearing},
	"location_type": {Shape: ShapeKeyBearing}, "outpost": {Shape: ShapeKeyBearing},
	"user_group": {Shape: ShapeKeyBearing}, "product": {Shape: ShapeKeyBearing},
	"role": {Shape: ShapeKeyBearing}, "secret": {Shape: ShapeKeyBearing},
	"secret_type": {Shape: ShapeKeyBearing}, "standard": {Shape: ShapeKeyBearing},
	"system": {Shape: ShapeKeyBearing}, "system_slot": {Shape: ShapeKeyBearing},
	"tag": {Shape: ShapeKeyBearing}, "variable": {Shape: ShapeKeyBearing},
	"vendor": {Shape: ShapeKeyBearing}, "component_type": {Shape: ShapeKeyBearing},
	"system_type": {Shape: ShapeKeyBearing},
	// slot_choice is named the same way system_slot is: within its owner
	// arc (owner_kind, standard_id, system_id). choice_alternate is named
	// within its choice (choice_id, name), one level narrower, the same
	// relationship component_type's root/child split already has.
	"slot_choice": {Shape: ShapeKeyBearing}, "choice_alternate": {Shape: ShapeKeyBearing},
	// A standard rule (#3205) is named within its standard, as a slot is.
	"system_event_rule": {Shape: ShapeKeyBearing},
	// Keyspace: a name, on the other rule.
	"property_type":        {Shape: ShapeKeyspace, Reason: "serial-number, a signal name referenced from drivers and templates"},
	"metric_type":          {Shape: ShapeKeyspace, Reason: "icmp-rtt-avg, a numeric-series name referenced from drivers and templates"},
	"event_type":           {Shape: ShapeKeyspace, Reason: "call-started, an occurrence name"},
	"severity_level":       {Shape: ShapeKeyBearing, Reason: "high, a named level rules and alarms reference"},
	"component_event_rule": {Shape: ShapeKeyBearing, Reason: "reach-lost, a rule an alarm names as what raised it"},
	"command_type":         {Shape: ShapeKeyspace, Reason: "set-input, a command name"},
	"component_calc_rule":  {Shape: ShapeKeyBearing, Reason: "temp-mean, a rule a calculated sample names as its producer"},
	"system_calc_rule":     {Shape: ShapeKeyBearing, Reason: "room-occupancy, a rule a system's calculated sample names as its producer"},
	"notification_type":    {Shape: ShapeKeyBearing, Reason: "alarm-raised, a message shape an action rule sends"},
	"correlation_rule":     {Shape: ShapeKeyBearing, Reason: "switch-port-down, a rule an alarm names as what linked it to its cause"},
	"dashboard":            {Shape: ShapeKeyBearing, Reason: "system-health, a set of widgets a person opens and an agent writes"},
	"notification_target":  {Shape: ShapeKeyBearing, Reason: "ops-chat, a destination an action rule sends to"},
	"action_rule":          {Shape: ShapeKeyBearing, Reason: "page-ops-high, a subscription a notification names as what queued it"},

	// A human identifier that is not a name. These are the exceptions worth stating.
	"person": {Shape: ShapeHumanNotAKey, Reason: "a username: its own rule and its own uniqueness, not the " +
		"entity name rule; a user route takes it beside the uuid (#163, #1133)"},
	"machine": {Shape: ShapeHumanNotAKey, Reason: "the username analogue for kind=machine: unique like one " +
		"(#563), on its own rule rather than the entity name rule; a user route takes it beside " +
		"the uuid, and a word that is both a username and a service name addresses neither (#1133)",
		NoLabel: "the identifier IS what every surface shows: userIdent resolves a service " +
			"user to service.name, and it cannot resolve to a label, which is optional and not unique"},
	"file": {Shape: ShapeHumanNotAKey, Reason: "a filename with an extension (codec-firmware-2.1.4.txt): not " +
		"unique and already the label; a file route takes it where exactly one file the caller can see " +
		"carries it, and the uuid always (#1133)",
		NoLabel: "its name is already the label, so a second string would be a second label rather " +
			"than the identifier a label sits beside (#613 out of scope, D1 deferred to #755)"},
	"task": {Shape: ShapeHumanNotAKey, Reason: "content-addressed, the id IS hash(interface, kind, schedule, " +
		"params), so a name would be a second identity for the same row"},
	"blob": {Shape: ShapeHumanNotAKey, Reason: "content-addressed by sha256, for the same reason",
		NoLabel: "no operator surface of its own: a blob is reached through the file that references " +
			"it, and nothing renders a blob row for a label to appear on"},
	"telemetry_receipt": {Shape: ShapeHumanNotAKey, Reason: "a publisher-minted batch id (the subject a batch " +
		"arrived on and its Nats-Msg-Id, ADR-0311), not a name: it identifies one landed ingest batch for as " +
		"long as its horizon keeps it",
		NoLabel: "no operator surface of its own: only the ingest's conflict check reads a receipt, and " +
			"nothing renders a receipt row for a label to appear on"},
	"oauth_code": {Shape: ShapeHumanNotAKey, Reason: "keyed by the hash of a minted authorization code (#2048), " +
		"not a name: it lives five minutes and is spent by its one exchange",
		NoLabel: "no operator surface of its own: only the token exchange reads a code"},
	"oidc_state": {Shape: ShapeHumanNotAKey, Reason: "keyed by the hash of a minted single sign-on state (#2362), " +
		"not a name: it lives ten minutes and is spent by its one callback",
		NoLabel: "no operator surface of its own: only the sign-in callback reads a state"},
	"oauth_refresh": {Shape: ShapeHumanNotAKey, Reason: "keyed by the hash of a minted refresh token (#2073), " +
		"not a name: it is spent by its one refresh and pruned when its credential rotates",
		NoLabel: "no operator surface of its own: only the refresh grant reads a refresh token"},
	"platform_server": {Shape: ShapeHumanNotAKey, Reason: "the identity a server boots under " +
		"(OMNIGLASS_SERVER_NAME, else its hostname), not an operator's name: a hostname need not be a " +
		"kebab token, and the server's component carries the operator-facing name (#1627)",
		NoLabel: "no operator surface of its own: the server is shown through its platform component, " +
			"which carries the label"},

	// Id only.
	"alarm":           {Shape: ShapeIDOnly},
	"schedule":        {Shape: ShapeKeyBearing, Reason: "campus-hours, a named set of open hours a place is assigned"},
	"service_hours":   {Shape: ShapeIDOnly, Reason: "a schedule assignment is set on a location, a system or the platform and is addressed through its owner, never named"},
	"outpost_binding": {Shape: ShapeIDOnly, Reason: "an outpost binding is set on a location, a component or the platform and is addressed through its owner, never named"},
	"alarm_snooze":    {Shape: ShapeIDOnly, Reason: "a snooze on an alarm, keyed by its owner (component or system) and dedup key; it is set and ended through an alarm, never named"},
	// A person's omnibot conversation (#2113): its owner types the name, unique
	// among their own, and only they ever see it.
	"assistant_conversation": {Shape: ShapeKeyBearing,
		NoLabel: "a private working name its owner picks to resume by; nobody else reads it, so there is no audience a friendlier string would be for"},
	"assistant_message": {Shape: ShapeIDOnly, Reason: "one message of a conversation (#2113), keyed by its conversation and place in it; read as the transcript, never named"},
	"audit_log":         {Shape: ShapeIDOnly}, "command": {Shape: ShapeIDOnly},
	"component_dependency":             {Shape: ShapeIDOnly, Reason: "a host link (#1648), keyed by its dependent and upstream; addressed through its dependent by kind and upstream, never named"},
	"connection_relationship":          {Shape: ShapeIDOnly, Reason: "a connection between two components (#3752); a relationship has no name, so it is addressed by its uuid"},
	"connection_relationship_protocol": {Shape: ShapeIDOnly, Reason: "one protocol a connection carries, keyed by the two"},
	"standard_connection":              {Shape: ShapeIDOnly, Reason: "a connection a standard declares between two positions in its slots (#3809); nobody names it, and it is read through the standard"},
	"system_connection_choice":         {Shape: ShapeIDOnly, Reason: "what one system decided about a connection its standard declares (#3809), keyed by the two; read through the system"},
	"connection_claim":                 {Shape: ShapeIDOnly, Reason: "one source that relies on a connection, keyed by the two"},
	"connection_edge":                  {Shape: ShapeIDOnly, Reason: "one component depending on another for one protocol, worked out from the connections and the host links"},
	"connection_kind_protocol":         {Shape: ShapeIDOnly, Reason: "one protocol a kind of connection carries, keyed by the two"},
	"connection_proposal":              {Shape: ShapeIDOnly, Reason: "a connection a discovery source proposes (#2875, #4167), keyed by its two ends, port and kind; decided in Approvals, never named"},
	"credential":                       {Shape: ShapeIDOnly},
	"oauth_client": {Shape: ShapeIDOnly, Reason: "an MCP client that registered itself (#2048) or is named by its metadata document URL (#2074), addressed by its client id; " +
		"the name it declared is shown at consent, is not unique and is no key"},
	"event": {Shape: ShapeIDOnly}, "impersonation_session": {Shape: ShapeIDOnly},
	"location_type_metric": {Shape: ShapeIDOnly}, "location_type_property": {Shape: ShapeIDOnly},
	"log_line": {Shape: ShapeIDOnly}, "metric": {Shape: ShapeIDOnly},
	"metric_series":              {Shape: ShapeIDOnly, Reason: "what a metric sample is a sample of (#1275), keyed by its type, owner, instance, provenance, source and collecting outpost; nothing addresses it by name"},
	"metric_trend":               {Shape: ShapeIDOnly, Reason: "a metric series' trend for one hour (#1276), keyed by series and hour; nothing addresses it by name"},
	"metric_trend_dirty":         {Shape: ShapeIDOnly, Reason: "a closed hour a late sample landed in (#1276), keyed by series and hour; the compaction's work list, never named"},
	"metric_trend_mark":          {Shape: ShapeIDOnly, Reason: "how far the trend compaction has announced and folded hours (#1276): one row, keyed by a constant true; nothing addresses it by name"},
	"property_state_trend":       {Shape: ShapeIDOnly, Reason: "the seconds a property series held a value in an hour something happened to it (#3169), keyed by series, hour and value; nothing addresses it by name"},
	"property_state_trend_dirty": {Shape: ShapeIDOnly, Reason: "a closed hour a late property transition landed in (#3169), keyed by series and hour; the rollup compaction's work list, never named"},
	"property_state_trend_end":   {Shape: ShapeIDOnly, Reason: "when a property series lost its last transition (#3169), keyed by series and instant; the rollup compaction's input, never named"},
	"property_state_trend_mark":  {Shape: ShapeIDOnly, Reason: "how far the time-in-state rollup has announced, folded and kept hours (#3169): one row, keyed by a constant true; nothing addresses it by name"},
	"metric_block":               {Shape: ShapeIDOnly, Reason: "an observed or calculated metric series' samples over one hour, day or week (#1528, #1534), keyed by series, span start, span and calc rule lineage; nothing addresses it by name"},
	"metric_block_mark":          {Shape: ShapeIDOnly, Reason: "how far the block folds have gone (#1528): one row, keyed by a constant true; nothing addresses it by name"},
	"metric_declared":            {Shape: ShapeIDOnly, Reason: "a command's intended metric row, the metric lane's declared tier (#1275); read through its command, never named"},
	"outpost_log":                {Shape: ShapeIDOnly},
	"users":                      {Shape: ShapeIDOnly}, "user_grant": {Shape: ShapeIDOnly},
	"user_group_member": {Shape: ShapeIDOnly}, "user_group_idp_mapping": {Shape: ShapeIDOnly},
	"product_metric": {Shape: ShapeIDOnly}, "product_property": {Shape: ShapeIDOnly},
	"property":        {Shape: ShapeIDOnly},
	"retired_sample":  {Shape: ShapeIDOnly, Reason: "a retired sample or event row kept for audit (ADR-1100), keyed by its lane and the row's own id; nothing addresses it by name"},
	"setting_binding": {Shape: ShapeIDOnly}, "standard_metric": {Shape: ShapeIDOnly},
	"standard_property": {Shape: ShapeIDOnly},
	"slot_fill":         {Shape: ShapeIDOnly, Reason: "a member, or a service through its link, filling one of a system's slots at a position (#3636, #3756), keyed by its own id; read and addressed through the slot"},
	// The one row omniglass lab writes into its own database (#1195); nobody
	// names or addresses it.
	"lab_mark": {Shape: ShapeIDOnly},
	"bus_ca":   {Shape: ShapeIDOnly, Reason: "the install's one bus certificate authority (#1250); nothing addresses it by name"},
	// One row per impaired simulated component, keyed by that component's uuid.
	"sim_impairment":                    {Shape: ShapeIDOnly},
	"sim_meeting":                       {Shape: ShapeIDOnly, Reason: "a meeting started by hand in a simulated room, reached through a component in the room; nothing addresses it by name"},
	"component_event_rule_state":        {Shape: ShapeIDOnly, Reason: "a rule's pending streak, keyed by rule, component and instance; nothing addresses it by name"},
	"component_event_rule_live":         {Shape: ShapeIDOnly, Reason: "when a rule last judged a sample, keyed by the rule's uuid; nothing addresses it by name"},
	"evaluation_partition_pass":         {Shape: ShapeIDOnly, Reason: "when a holder last passed a partition, keyed by the partition number; nothing addresses it by name"},
	"component_event_due":               {Shape: ShapeIDOnly, Reason: "a series a component event rule reads that a landing marked for the pipeline to evaluate (#3309), keyed by component, lane, key, instance and source; nothing addresses it by name"},
	"correlation_rule_version":          {Shape: ShapeIDOnly, Reason: "one row, a number that goes up with every write to the correlation rules (#4174), so a server knows when the rules it keeps in memory are old; never named"},
	"past_correlation_rule":             {Shape: ShapeIDOnly, Reason: "a correlation rule as it was before a change, kept while an alarm that opened under it is open (#4197); it carries the rule's name for the log alone and nothing addresses it"},
	"correlation_link":                  {Shape: ShapeIDOnly, Reason: "a link a related_to rule made between two events (#4198), read only beside one of its ends; never named"},
	"related_candidate":                 {Shape: ShapeIDOnly, Reason: "a recent event a related_to rule may still link (#4198), pruned once past every rule's time limit; never named"},
	"related_state":                     {Shape: ShapeIDOnly, Reason: "one row, how far the related_to pass has read and under which version of the rules (#4198); never named"},
	"alarm_root_recheck_due":            {Shape: ShapeIDOnly, Reason: "a component whose dependency was removed or changed (#3663), or whose alarm's root got a root of its own (#3741), or whose alarm was a root and got one (#4132), so the quiet alarms on and below it are checked again, or whose alarm's check for a cause failed (#4413), so it is run again; the sweep's work list, never named"},
	"location_health_recount_due":       {Shape: ShapeIDOnly, Reason: "a location the #4569 upgrade listed to have its health recounted once at boot (#4061); a work list, never named"},
	"health_recompute_due":              {Shape: ShapeIDOnly, Reason: "a component whose health cause moved under a write that must not wait on its health locks (#3102); the sweep's work list, never named"},
	"health_transition":                 {Shape: ShapeIDOnly, Reason: "one change to an owner's health (#4170), keyed by its own id, which orders them; read as the owner's history, never named"},
	"component_event_rule_firing":       {Shape: ShapeIDOnly, Reason: "one place a rule is firing, keyed by rule, component and instance; nothing addresses it by name"},
	"component_event_rule_binding":      {Shape: ShapeIDOnly, Reason: "where a component event rule applies, a product or a component, with its overrides (#3224); keyed by rule and point"},
	"component_calc_rule_pending":       {Shape: ShapeIDOnly, Reason: "a component calc rule's pending work on an owner, keyed by rule and owner; nothing addresses it by name"},
	"component_calc_rule_fold_hour":     {Shape: ShapeIDOnly, Reason: "a component calc rule fold's kept partial of one closed hour (#3103), keyed by rule, input, owner and hour; nothing addresses it by name"},
	"component_calc_rule_state":         {Shape: ShapeIDOnly, Reason: "a component calc rule's last outcome on an owner, keyed by rule and owner; nothing addresses it by name"},
	"component_calc_rule_input":         {Shape: ShapeIDOnly, Reason: "one input of a component calc rule, keyed by rule and position; its alias is an expression's binding, not an address"},
	"component_calc_rule_binding":       {Shape: ShapeIDOnly, Reason: "where a component calc rule computes, with its overrides (#3256); keyed by rule and point"},
	"component_calc_rule_variable_read": {Shape: ShapeIDOnly, Reason: "a variable a component calc rule or an overriding binding reads (#3256), derived from the reduce at save; what a variable write marks again, never named"},
	"system_calc_rule_pending":          {Shape: ShapeIDOnly, Reason: "a system calc rule's pending work on an owner, keyed by rule and owner; nothing addresses it by name"},
	"system_calc_rule_fold_hour":        {Shape: ShapeIDOnly, Reason: "a system calc rule fold's kept partial of one closed hour (#3103), keyed by rule, input, owner and hour; nothing addresses it by name"},
	"system_calc_rule_state":            {Shape: ShapeIDOnly, Reason: "a system calc rule's last outcome on an owner, keyed by rule and owner; nothing addresses it by name"},
	"system_calc_rule_input":            {Shape: ShapeIDOnly, Reason: "one input of a system calc rule, keyed by rule and position; its alias is an expression's binding, not an address"},
	"system_calc_rule_binding":          {Shape: ShapeIDOnly, Reason: "where a system calc rule computes, with its overrides (#3256); keyed by rule and point"},
	"system_calc_rule_variable_read":    {Shape: ShapeIDOnly, Reason: "a variable a system calc rule or an overriding binding reads (#3256), derived from the reduce at save; what a variable write marks again, never named"},
	"value_lost":                        {Shape: ShapeIDOnly, Reason: "a type an owner lost its last value of with a link (#4369), keyed by owner and type; the evaluators' record, never named"},
	"calc_fold_dirty":                   {Shape: ShapeIDOnly, Reason: "a closed hour of an owner's key that changed after a fold kept it (#3103), keyed by owner, type and hour; the folds' invalidation, never named"},
	"endpoint_live":                     {Shape: ShapeIDOnly, Reason: "when an endpoint last delivered a batch, keyed by the endpoint's uuid; nothing addresses it by name"},
	"component_push_live":               {Shape: ShapeIDOnly, Reason: "when a component last pushed a batch that landed (#3633), keyed by the component's uuid; nothing addresses it by name"},
	"record_presence_pass":              {Shape: ShapeIDOnly, Reason: "when the record presence pass last ran (#3633): one row, keyed by a constant true; nothing addresses it by name"},
	"record_presence_state":             {Shape: ShapeIDOnly, Reason: "the listed-by-service the server last wrote for one owner and one service, and the instance it wrote it under (#3633), keyed by both; nothing addresses it by name"},
	"record_presence_watch":             {Shape: ShapeIDOnly, Reason: "since when a service that lists records has been unheard, and when it was last heard again (#3633), keyed by the component's uuid; nothing addresses it by name"},
	"pushed_component_watch":            {Shape: ShapeIDOnly, Reason: "since when the server has waited to hear from a component that only pushes (#3633), keyed by the component's uuid; nothing addresses it by name"},
	"action_rule_target":                {Shape: ShapeIDOnly, Reason: "a target an action rule sends to, keyed by rule and target; nothing addresses it by name"},
	"action_rule_opt_out":               {Shape: ShapeIDOnly, Reason: "a person opted out of a rule, keyed by rule and user; nothing addresses it by name"},
	"notification":                      {Shape: ShapeIDOnly, Reason: "one message on its way, keyed by its uuid (the Idempotency-Key a receiver sees); nothing addresses it by name"},
	"webhook_token":                     {Shape: ShapeIDOnly, Reason: "a webhook endpoint's token binding, keyed by the endpoint's uuid and found by the token's digest; nothing addresses it by name"},
	"unclaimed_source":                  {Shape: ShapeIDOnly, Reason: "a sender no endpoint claims, one row per listener host, transport and source address; read as a list, never addressed by name"},
	"manages_relationship":              {Shape: ShapeIDOnly, Reason: "a component managing a system or another component on one record (#3632, #3633); a relationship has no name, so it is addressed by its uuid"},
	"schedules_relationship":            {Shape: ShapeIDOnly, Reason: "a booking service scheduling a system on one record (#3633); a relationship has no name, so it is addressed by its uuid"},
	"membership_relationship":           {Shape: ShapeIDOnly, Reason: "a component or child system that is a member of a system (#3636); a relationship has no name, so it is addressed by its uuid"},
	"command_hold":                      {Shape: ShapeIDOnly, Reason: "a component a command sent through another holds while it takes it down (#3633), keyed by command and component; read through its command, never named"},
	"manages_relationship_live":         {Shape: ShapeIDOnly, Reason: "when a managing component last reported a manages relationship's record, keyed by the relationship's uuid; nothing addresses it by name"},
	"relationship_history":              {Shape: ShapeIDOnly, Reason: "one write to a relationship, both ends' names copied at the write (#3632); read through its relationship, never addressed on its own"},
	"property_observed":                 {Shape: ShapeIDOnly, Reason: "when a property series last observed its value (#3091), keyed by owner, type, instance, provenance and observer as the transition guard's series is; nothing addresses it by name"},
	"table_read":                        {Shape: ShapeIDOnly, Reason: "when a table an endpoint's poll reads was last read whole (#2886), keyed by the endpoint's uuid and its poll's function; nothing addresses it by name"},
	"table_instance":                    {Shape: ShapeIDOnly, Reason: "a row a table read has seen (#2886), keyed by its table and the instance the read named it; read by liveness, never addressed on its own"},
	"deleted_endpoint_instance":         {Shape: ShapeIDOnly, Reason: "an instance a deleted endpoint read (#2903), keyed by its component, instance and source until retention drops its series; nothing addresses it by name"},
	"record_value_move":                 {Shape: ShapeIDOnly, Reason: "what a change of link still has to do to a record's stored values (#3820), a row a lane or a series; worked through and deleted, never addressed by name"},
	"unmatched_record":                  {Shape: ShapeIDOnly, Reason: "a record a service reported that no relationship names, one row per service, key and value; read as the service's list, never addressed by name"},
	"match_key":                         {Shape: ShapeIDOnly, Reason: "a property type some driver matches records by (#3760), keyed by its uuid; nothing addresses it by name"},
	"match_value":                       {Shape: ShapeIDOnly, Reason: "what a component or system says of itself for a field drivers compare (#3760), keyed by owner, field and who said it; looked up by value, never addressed by name"},
	"match_due":                         {Shape: ShapeIDOnly, Reason: "one mark per write the matching pass has to look at again (#3760); its work list, never named"},
	"match_ended":                       {Shape: ShapeIDOnly, Reason: "a link a person ended that a match must never propose again (#3760), one row per service, record and target; read by the pass, never named"},
	"service_record":                    {Shape: ShapeIDOnly, Reason: "a record a service reported and what its driver's match found for it (#3760), one row per service, key and value; read through the service, never addressed by name"},
	"service_record_field":              {Shape: ShapeIDOnly, Reason: "one field a service's record said (#3760), keyed by the record and the field; looked up by value, never addressed by name"},
	"approval_rejection":                {Shape: ShapeIDOnly, Reason: "an approvals inbox item a person rejected (#3761), keyed by its kind and record; read by the inbox, never addressed by name"},
	"manages_match":                     {Shape: ShapeIDOnly, Reason: "the match line that made a link, from when a match made links by itself (#3760, #3889), keyed by the link; read through it, never addressed by name"},
	"system_slot_product":               {Shape: ShapeIDOnly}, "system_slot_type": {Shape: ShapeIDOnly},
	"system_slot_standard":               {Shape: ShapeIDOnly, Reason: "a standard a slot that holds systems accepts (#3657), keyed by the slot and the standard; written and read through the slot"},
	"alarm_slot":                         {Shape: ShapeIDOnly, Reason: "what a system's alarm names (#3204, #3655): a slot, a member of it, or a member in no slot (#3696), once per member; keyed by its own id, read through its alarm, never addressed on its own"},
	"system_slot_override":               {Shape: ShapeIDOnly, Reason: "a system's override of a slot's declaration (#3206), keyed by the system and the slot; addressed through the slot"},
	"system_event_rule_change":           {Shape: ShapeIDOnly, Reason: "when the newest write that changed what a system's rules read or ask was (#3697), one row a system; read only to date its alarms, never named"},
	"system_event_rule_due":              {Shape: ShapeIDOnly, Reason: "one mark per write that moved a system's system event rules (#3207, #3650); the sweep's work list, never named"},
	"system_event_rule_binding":          {Shape: ShapeIDOnly, Reason: "where a system event rule applies, the platform, a standard or a system, with its overrides (#3224, #3655); keyed by rule and point"},
	"system_event_rule_state":            {Shape: ShapeIDOnly, Reason: "a system event rule's pending streak, keyed by rule, system and fill; nothing addresses it by name"},
	"system_event_rule_read":             {Shape: ShapeIDOnly, Reason: "a key a system event rule or an overriding binding reads on a slot, on every member or on its system (#3207, #3253, #3696), derived from criteria at save; the dispatch index, never named"},
	"system_event_rule_firing":           {Shape: ShapeIDOnly, Reason: "one place a system event rule is firing, keyed by rule, system and fill (#3253); nothing addresses it by name"},
	"system_event_rule_variable_read":    {Shape: ShapeIDOnly, Reason: "a variable a system event rule or an overriding binding reads (#3255), derived from criteria at save; what a variable write evaluates again, never named"},
	"component_event_rule_variable_read": {Shape: ShapeIDOnly, Reason: "a variable a component event rule or an overriding binding reads (#3255), derived from criteria at save; what a variable write evaluates again, never named"},
	"tag_binding":                        {Shape: ShapeIDOnly},
	// catalog_shadow holds an operator's version of a shipped catalog row
	// (#655, ADR-0095). Nobody names it: it is addressed by the row it shadows,
	// (catalog, row_id), and row_id is that row's uuid. Operators never see it
	// at all, since every read resolves it over the official row.
	"catalog_shadow": {Shape: ShapeIDOnly, Reason: "addressed by the catalog row it shadows, never named"},
	// label_rule holds the global tier of the label rules (#682, ADR-0098), one
	// row per labelled entity kind: a text primary key and no uuid at all.
	"label_rule": {Shape: ShapeFixedKey, Reason: "keyed by the entity kind it applies to (component, system, location), a closed set the table's own CHECK enforces"},
	// reserved_key mirrors the keys writerclass reserves (#1447): the code
	// declares the set, and the boot seed holds the table to it.
	"reserved_key": {Shape: ShapeFixedKey, Reason: "keyed by a name writerclass reserves, a closed set the code declares and the boot seed reconciles the table to"},
	// relationship_type is the relationship type catalog (#3632): the code
	// declares each type, and the boot seed holds the table to them.
	"relationship_type": {Shape: ShapeFixedKey, Reason: "keyed by a relationship type's name, a closed set the code declares and the boot seed reconciles the table to"},
	// port_type is the port type catalog (#3808): the code declares each
	// type, and the boot seed holds the table to them.
	"port_type": {Shape: ShapeFixedKey, Reason: "keyed by a port type's name, a closed set the code declares and the boot seed reconciles the table to"},
	// The connection catalog (#3752): the code declares every row, and the
	// boot seed writes them.
	"connection_medium":   {Shape: ShapeFixedKey, Reason: "keyed by a medium's name, a closed set the code declares and the boot seed writes"},
	"connection_protocol": {Shape: ShapeFixedKey, Reason: "keyed by a protocol's name, a closed set the code declares and the boot seed writes"},
	"connection_kind":     {Shape: ShapeFixedKey, Reason: "keyed by a kind of connection's name, a closed set the code declares and the boot seed writes"},
	"rule_reconcile_mark": {Shape: ShapeIDOnly},
	// lease is the clock's job leases (#3301): the code declares each job's name.
	"system_health_switch": {Shape: ShapeIDOnly},
	"lease":                {Shape: ShapeFixedKey, Reason: "keyed by the name of a job the code registers on the clock, a closed set the binary declares"},
}

// KeyProvedElsewhere excuses a name-bearing table from the behavioural create sweep,
// with the reason it cannot be reached that way. Classification without proof is a
// claim and not a guard, so the excuse is written down rather than inferred.
var KeyProvedElsewhere = map[string]string{
	"role":             "seeded only, no create path on the gateway",
	"secret_type":      "seeded only, no create path on the gateway",
	"slot_choice":      "seeded only, no create path on the gateway",
	"choice_alternate": "seeded only, no create path on the gateway",
	"endpoint": "the name is server-derived, not operator-typed: EndpointSpec carries no Name " +
		"and the column is set from spec.Transport, a name the code registry already validated",
}

// IdentityShapesJSON renders the declaration for the docs, the same way
// config.FactsJSON renders the env-var reference. The docs then have no hand-written
// list of which table is which, which is the class of artifact that always drifts.
func IdentityShapesJSON() ([]byte, error) {
	type row struct {
		Table          string `json:"table"`
		Shape          string `json:"shape"`
		Reason         string `json:"reason,omitempty"`
		ProvedElsewhen string `json:"proved_elsewhere,omitempty"`
		// Labelled is the third column of the triad, published so the docs can
		// render which tables carry the friendly string rather than restate it.
		// A table nobody names is false with no reason: the shape is the reason.
		Labelled bool   `json:"labelled"`
		NoLabel  string `json:"no_label,omitempty"`
	}
	out := make([]row, 0, len(IdentityShapes))
	for table, id := range IdentityShapes {
		out = append(out, row{
			Table:          table,
			Shape:          string(id.Shape),
			Reason:         id.Reason,
			ProvedElsewhen: KeyProvedElsewhere[table],
			Labelled:       id.Shape.NameBearing() && id.NoLabel == "",
			NoLabel:        id.NoLabel,
		})
	}
	// Sorted so a regeneration is a no-op unless a fact changed.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Table < out[j-1].Table; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return json.MarshalIndent(map[string]any{
		"//":     "generated by make gen (cmd/identitygen); do not edit",
		"tables": out,
	}, "", "  ")
}
