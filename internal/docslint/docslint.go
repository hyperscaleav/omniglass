// Package docslint holds the documentation lint suite: mechanical checks that
// keep the hand-written docs from drifting away from the code, run as ordinary
// Go tests so the `make test` gate (and `/ship-slice`) inherits them.
//
// The suite grew out of the 2026-07-30 drift audit, which found that the two
// fully generated doc artifacts (the ERD, the CLI reference) were accurate
// while nearly every hand-written claim about a built surface had drifted.
// Each lint here turns one audited drift class into a check.
//
// Slice 1 (#437): the banned-vocabulary lint and the decisions-format lint.
// Later slices add route, permission, make-target, env-var, and file-path
// lints, and a storage-table lint over the generated schema facts.
package docslint

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/vocab"
)

// DocsRoot is the content root the lints scan, relative to this package.
var DocsRoot = filepath.Join("..", "..", "docs", "src", "content", "docs")

// TapesRoot is the directory of demo tapes (VHS scripts). People read their
// comment lines and typed commands in the recorded demos, so the vocabulary
// scan reads them too (#3641).
var TapesRoot = filepath.Join("..", "..", "scripts", "demo")

// BannedTerm is a retired identifier or vocabulary item that must not appear
// in current-tense documentation. Every ADR that retires a term appends an
// entry here in the same PR (the rename ripple).
type BannedTerm struct {
	// Pattern matches the retired term. Word-ish boundaries are the entry's
	// own responsibility so each term can decide how strict to be.
	Pattern *regexp.Regexp
	// Replacement names what to write instead.
	Replacement string
	// Origin is the decision that retired the term.
	Origin string
	// Allow, when set, matches the phrasings that keep the word: a Pattern
	// match lying wholly inside an Allow match is ordinary English, not the
	// retired term. For a word whose retired sense shares its spelling with
	// live ones (place the noun, against place the verb and "in place").
	Allow *regexp.Regexp
}

// Banned is the denylist: the identifiers retired here, then every retired
// word in the product vocabulary (internal/vocab/terms.yaml, #2029), which is
// where a retired operator noun goes. Order is presentation only.
var Banned = append(retiredIdentifiers, vocabularyRetired()...)

// vocabularyRetired is the product vocabulary's retired words in the
// denylist's shape.
func vocabularyRetired() []BannedTerm {
	var out []BannedTerm
	for _, b := range vocab.MustLoad().Banned() {
		out = append(out, BannedTerm{Pattern: b.Pattern, Replacement: b.Replacement, Origin: b.Origin, Allow: b.Allow})
	}
	return out
}

// retiredIdentifiers are the retired identifiers, routes, flags and phrasings
// that are not a product noun.
var retiredIdentifiers = []BannedTerm{
	{
		// One correlation rule covered lost power, lost network and a host that is
		// down (#4574). Each has a rule of its own now.
		Pattern:     regexp.MustCompile(`\bupstream-down\b`),
		Replacement: "upstream-power-lost, upstream-network-lost or host-down",
		Origin:      "ADR-4174",
	},
	{
		// What a cable joins is a connection (#4165): a power, path or signal
		// dependency was the API's word for it, and dependent_ports the rule
		// language's word for the ports one leaves from.
		Pattern:     regexp.MustCompile(`\bdependent_ports\b|(?i)\b(?:power|path|signal)` + "`?" + ` (?:dependenc(?:y|ies)|edges?)\b`),
		Replacement: "connection (a power cord, a network link, an HDMI cable), and component.connection_ports.network.source for the ports",
		Origin:      "ADR-4165",
	},
	{
		// The create form's precondition field, retired by ADR-0104's #702-review
		// amendment: it binds the drafted NAME, because a name carries the stem
		// and the suppression rule as well as the number and an ordinal claim was
		// met by a create that landed a name the form never showed. Both spellings,
		// since the CLI flag is the one an operator types. The files that
		// still carry the old word (the decision log and the generated CLI
		// reference) are the allowlisted historical and generated
		// ones, so this catches a current-tense page reintroducing it.
		Pattern:     regexp.MustCompile(`\bexpected_ordinal\b|--expected-ordinal\b`),
		Replacement: "expected_name, the drafted NAME a create form posts back",
		Origin:      "ADR-0104",
	},
	{
		// The catalog blade's destructive slot, renamed by ADR-0115: it named
		// the thing being restored FROM rather than the thing being restored TO,
		// and the console's other restore (Settings, the pen) already said
		// default. Not a symbol, so nothing else catches it, and it is live
		// operator copy on two catalogs. The decision log keeps
		// it, as a vocabularyAllowed historical record.
		Pattern:     regexp.MustCompile(`(?i)\bRestore shipped\b`),
		Replacement: "Restore default, the one restore vocabulary the console uses",
		Origin:      "ADR-0115",
	},
	{
		// Two synonyms the corpus invented for the identifier. Neither is a symbol,
		// so nothing else catches them, and both survived the first vocabulary sweep
		// on ten pages: "technical name" appeared 21 times in the generated CLI
		// reference alone, from a Huma doc: tag. A third word for the identifier is
		// exactly what the triad exists to stop (ADR-0076).
		Pattern:     regexp.MustCompile(`(?i)\btechnical names?\b|\bkebab handles?\b`),
		Replacement: "name (the identifier), or label (the friendly string)",
		Origin:      "ADR-0076",
	},
	{
		// The identity triad settled on id / name / label (ADR-0076). These
		// two validators were the platform's other name rules and are DELETED, not
		// renamed: ValidateName picks the rule from the table's declared identity
		// shape, so a page naming either one is telling a contributor to call
		// something that no longer exists.
		Pattern:     regexp.MustCompile(`\bValidateEntityKey\b|\bkey\.ValidateKey\b`),
		Replacement: "storage.ValidateName, which picks the rule from the table's declared identity shape",
		Origin:      "ADR-0076",
	},
	{
		// The sentinels moved with the vocabulary.
		Pattern:     regexp.MustCompile(`\bErrInvalidEntityKey\b|\bErrEntityKeyIsUUID\b`),
		Replacement: "ErrInvalidEntityName / ErrEntityNameIsUUID",
		Origin:      "ADR-0076",
	},
	{
		// Split out of the generic datapoint entry below and placed BEFORE it,
		// because first-match-wins and the generic replacement is wrong here: a
		// log_datapoint did not become a property or a sample, it was retired
		// into a different lane entirely (ADR-0066).
		Pattern:     regexp.MustCompile(`(?i)log_datapoints?`),
		Replacement: "log_line (the raw ingest lane) or event (the derived occurrence)",
		Origin:      "ADR-0066",
	},
	{
		// The datapoint noun family: datapoint, datapoints, datapoint_type,
		// metric_datapoint, state_datapoint.
		Pattern:     regexp.MustCompile(`(?i)[a-z_]*datapoint[a-z_]*`),
		Replacement: "property (the signal), sample (the observation), or current value (the latest)",
		Origin:      "ADR-0065",
	},
	{
		// The one column in the schema where `label` meant an IDENTIFIER, renamed
		// by ADR-0111 ahead of the sweep that gives the word to the friendly string
		// on eighteen other tables. Spelled with the table, so it cannot catch the
		// ordinary noun.
		Pattern:     regexp.MustCompile(`\bservice\.label\b|\bsvcBody\.Label\b`),
		Replacement: "machine.name, a machine user's identifier",
		Origin:      "ADR-0111",
	},
	{
		// The stored function that resolved a user to its identifier, dropped
		// by ADR-0110. It is a retired schema OBJECT, so a page naming it is telling
		// a contributor to call something that is not there; and it is a retired
		// WORD, since both its branches returned an identifier and never a label.
		Pattern:     regexp.MustCompile(`\bprincipal_label\b`),
		Replacement: "the gateway's identifier resolution (internal/storage/user_ident.go)",
		Origin:      "ADR-0110",
	},
	{
		Pattern:     regexp.MustCompile(`caused_by_event_id`),
		Replacement: "source_event_id",
		Origin:      "ADR-0066",
	},
	{
		Pattern:     regexp.MustCompile(`--mode[ =]node`),
		Replacement: "omniglass outpost run",
		Origin:      "ADR-0058",
	},
	{
		Pattern:     regexp.MustCompile(`\bListView\b`),
		Replacement: "ListShell with a FlatList or TreeList body",
		Origin:      "the list-surface split",
	},
	{
		// The simulator catalog's room archetypes and fleet manifests retired
		// (#914): a simulated system is built to a standard, and a fleet is
		// the dev seed's or a scale lab scenario.
		Pattern:     regexp.MustCompile(`(?i)\b(system profile|fleet manifest|fleet compiler)s?\b`),
		Replacement: "a standard (a simulated system) or a scale lab scenario (a fleet)",
		Origin:      "ADR-0914",
	},
	{
		Pattern:     regexp.MustCompile(`\bUpsertOfficial\b`),
		Replacement: "the per-catalog upserts (UpsertPropertyType and siblings)",
		Origin:      "internal/storage/catalogs.go",
	},

	// The fleet-model wave. Each of these was retired by an ADR that shipped
	// without its denylist entry, which is why the terms survived in the docs
	// long enough for the 2026-07-30 audit to find them.
	//
	// component_type is NOT here. ADR-0047 retired it (a flat classifier beside
	// component); ADR-0085 partially reverses that, returning it as a nested
	// catalog above product, so the identifier is current vocabulary again,
	// deliberately in a different shape. A denylist entry cannot express
	// "banned, except in its own reintroduced meaning", so the fix is removal,
	// not an exemption; the term's dead sense (component.component_type, the
	// flat table) survives only in the historical ADR-0047 prose, which the
	// retirement-marker exemption below already protects.
	//
	// system_type is NOT here either, and left for exactly the same reason
	// (ADR-0096). ADR-0048 retired it as the COLUMN name for what is now
	// system.standard_id; ADR-0096 reuses the identifier for a new TABLE, the
	// system type taxonomy, with a system.system_type_id pointing at it. The
	// two are different objects and the live one is current vocabulary, so the
	// entry had to go rather than gain an exemption every sentence about the
	// catalog would need. The dead sense survives in the historical ADR-0048
	// prose, under the same retirement-marker exemption.
	{
		Pattern:     regexp.MustCompile(`\bfield_definition\b`),
		Replacement: "product_property (the declared-property contract)",
		Origin:      "ADR-0047",
	},
	{
		Pattern:     regexp.MustCompile(`\bfield_value\b`),
		Replacement: "a declared property series row",
		Origin:      "ADR-0047",
	},

	// The naming rules of ADR-0072. Scoped tightly: a bare \bEvent\b would collide
	// with the live event table, event_type, component_event_rule, and EventWrite, which are
	// all current vocabulary. Only the retired identifiers are named.
	{
		Pattern:     regexp.MustCompile(`\b(MetricSampleEvent|StateSampleEvent|EventOccurrence)\b`),
		Replacement: "MetricSampleWrite, PropertySampleWrite, or EventWrite",
		Origin:      "ADR-0072",
	},
	{
		// The proto message and its old file, not the word "event".
		Pattern:     regexp.MustCompile("(?i)protobuf `?Event`?|og/v1/event\\.proto|event\\.pb\\.go"),
		Replacement: "TelemetryBatch (proto/og/v1/telemetry.proto)",
		Origin:      "ADR-0072",
	},

	// The template retirement (ADR-0071). Scoped to the versioned-shape TABLES on
	// purpose: the word "template" is not retired, it is redefined. A clonable
	// example is exactly what an operator means by "start from a template", so
	// prose like "start from a template" is correct and must not trip the lint.
	// What died is the versioned shape an instance pins, its _version rows and
	// its member table. (The bare kind names component_template and
	// system_template were the catalog's kinds again under ADR-0827, until
	// ADR-3287 retired both, below.)
	{
		Pattern:     regexp.MustCompile(`\bcomponent_template_version\b`),
		Replacement: "product (the device shape) with its product_property contract",
		Origin:      "ADR-0071",
	},
	{
		Pattern:     regexp.MustCompile(`\bsystem_template_(version|member)\b`),
		Replacement: "standard (the composition shape) and system_slot (the slots)",
		Origin:      "ADR-0071",
	},

	// System and component templates retired with a hard cut (ADR-3287): a
	// system is created with a product per slot by POST /systems, a component
	// from its product. The kind names, the prose and the removed routes go.
	// The standard template is the one kind left.
	{
		Pattern:     regexp.MustCompile(`(?i)\bsystem[ _]templates?\b`),
		Replacement: "a standard, and POST /systems given slots (a product per slot)",
		Origin:      "ADR-3287",
	},
	{
		Pattern:     regexp.MustCompile(`(?i)\bcomponent[ _]templates?\b`),
		Replacement: "the component's product (POST /components)",
		Origin:      "ADR-3287",
	},
	{
		Pattern:     regexp.MustCompile(`/(systems|components):createFromTemplate\b`),
		Replacement: "POST /systems given slots, or POST /components",
		Origin:      "ADR-3287",
	},
	// Location templates retired too (#3307): location types are customer
	// data, so a shipped subtree assumes a layout; copying a subtree is #1330's.
	{
		Pattern:     regexp.MustCompile(`(?i)\blocation[ _]templates?\b`),
		Replacement: "the fleet's own locations, created one at a time or in a batch (POST /locations:batchCreate)",
		Origin:      "ADR-3287",
	},
	{
		Pattern:     regexp.MustCompile(`/locations:createFromTemplate\b`),
		Replacement: "POST /locations or POST /locations:batchCreate",
		Origin:      "ADR-3287",
	},

	// The template layer's custom methods were :fork (a standard) and
	// :instantiate (a component, a system, a place subtree) for one day before
	// the ruling that one verb names one thing across all four kinds: a custom
	// method names what differs from Create, and the difference is the
	// template input (ADR-0827).
	{
		Pattern:     regexp.MustCompile(`:(fork|instantiate)\b`),
		Replacement: ":createFromTemplate (the template input is what differs from Create)",
		Origin:      "ADR-0827",
	},

	// The ADR-0063 name foundation retired property_value for the store; the
	// ADR-0079 fold then retired the store itself, so the replacement names the
	// series model rather than the intermediate cache.
	{
		Pattern:     regexp.MustCompile(`\bproperty_value\b`),
		Replacement: "a property series row (a declared value is a row with provenance='declared'; the current value is the latest row per series)",
		Origin:      "ADR-0079",
	},
	{
		// Safe against property_type_id, which does not contain property_id.
		Pattern:     regexp.MustCompile(`\bproperty_id\b`),
		Replacement: "property_type_id",
		Origin:      "ADR-0063",
	},
	{
		// ADR-0067 sourced calendars through an "interface_type is a driver"
		// clause, which a table invites: any string fits, so a vendor API name
		// lands where a transport belongs. ADR-0073 retracts it and makes the
		// transport a code registry. Matches the claim, not the two nouns.
		Pattern:     regexp.MustCompile(`(?i)interface_type[^a-zA-Z0-9]{1,6}(?:is|as)[^a-zA-Z0-9]{1,6}a[^a-zA-Z0-9]{1,6}driver`),
		Replacement: "a transport plus a driver (a driver consumes transports, it is never one)",
		Origin:      "ADR-0073",
	},
	{
		// interface_type was described as the "protocol-and-style registry"
		// before ADR-0039 named it the transport; the phrase reads as though the
		// registry owns protocol handling, which is the driver's job.
		Pattern:     regexp.MustCompile(`(?i)protocol-and-style registry`),
		Replacement: "transport registry",
		Origin:      "ADR-0073",
	},

	// The five-lane wave (ADR-0079). The word "state" alone is NOT bannable
	// (a health state is a concept, the record/state lane is current
	// vocabulary), so only the precise table senses are named: the bare token
	// in backticks (the only code entity ever called `state` was the sample
	// table, now `property`; hyphenated names like `power-state` cannot match
	// because the backtick must sit immediately before the word), the
	// state-plus-storage-noun compounds, and the old two-table pairing. A
	// generated parameter row in the reference pages is exempt in
	// ScanVocabulary, not here (generatedParamRow).
	{
		// The compound arm refuses a leading hyphen ([^-\w]) rather than using \b,
		// so "steady-state rows" and its solid-state cousins stay legal prose.
		Pattern:     regexp.MustCompile("(?i)`state`|(?:^|[^-\\w])state (?:tables?|series|samples?|rows?|sinks?|kinds?)\\b|\\bmetric`? ?/ ?`?state\\b"),
		Replacement: "property (the value lane): the sample tables are `metric` and `property`",
		Origin:      "ADR-0079",
	},
	{
		// The Go identifiers of the state-table era, deleted with the rename:
		// the write struct, the insert, and the latest/transition readers.
		Pattern:     regexp.MustCompile(`\b(?:StateSampleWrite|InsertStateSamples|LatestState\w*|StateTransitions)\b`),
		Replacement: "PropertySampleWrite / InsertPropertySamples / LatestProperty / PropertyTransitions",
		Origin:      "ADR-0079",
	},
	{
		// The dotted-name vocabulary of the two-rule era, retired when the name
		// rule collapsed to one kebab token (#586). The bare word "dotted" stays
		// legal (retirement prose needs it); these compounds only ever described
		// the dead rule, and each survived a manual sweep at least once before
		// this entry existed.
		Pattern:     regexp.MustCompile(`(?i)\bdot-(?:joined|hierarchied|segmented)\b`),
		Replacement: "a single kebab token: every name is one segment, no dots",
		Origin:      "ADR-0079",
	},
	{
		// The generic permission resource of the pre-split Types page. The bare
		// word "type" is everywhere and legal; only the resource:action stamp
		// form is dead, and the verb suffix keeps "Issue Type" and its cousins
		// out of reach.
		Pattern:     regexp.MustCompile("`?\\btype:(?:read|create|update|delete)\\b`?"),
		Replacement: "location_type:<action>, the catalog's own resource",
		Origin:      "ADR-0082",
	},
	{
		// The lane collective noun. Four lanes are telemetry; the command lane
		// is an instruction you issue, so calling all five "telemetry" makes a
		// command a reading. The lane STRUCTURE (ADR-0079) stands; only the
		// noun retired. ADR anchors and history quote it under the standing
		// exemptions.
		Pattern:     regexp.MustCompile(`(?i)\btelemetry lanes\b`),
		Replacement: "signal lanes (four inbound, one outbound; a command is not a reading)",
		Origin:      "ADR-0084",
	},

	// The capability retirement (#626). "Capability" alone is NOT bannable: the
	// word is ordinary English throughout the corpus in senses that have nothing
	// to do with the catalog (a governed AI capability, a capability-checked
	// route meaning permission-gated, the capability-wrapping test-tier carve-out
	// for raw sockets and ICMP, a template's capability manifest, a page's
	// Design/Partial/Built status per documented capability). Only the retired
	// catalog's own identifiers are named: the five dropped tables, the Go
	// symbols the health rollup and slot assignment used to call, the routes,
	// and the permission stamp. capability-gated staffing retires with them: an
	// occupant now satisfies its slot when its component's own verdict is
	// healthy (internal/health), nothing about what it "provides".
	{
		Pattern: regexp.MustCompile(`\b(?:component_capability|product_capability|alarm_capability|system_slot_capability)\b`),
		Replacement: "the typed-slot guard (system_slot_type, system_slot_product) for assignment; " +
			"a component's own verdict, from its active alarms, for health",
		Origin: "#626",
	},
	{
		// The catalog table itself and its CRUD surface, scoped to the
		// code-formatted token so the sentence "a governed capability" stays
		// legal: only a backticked `capability`/`capabilities`, the registry
		// phrase, the retired Go symbols, and the permission stamp are named.
		Pattern: regexp.MustCompile("`capabilit(?:y|ies)`|\\bcapability registr(?:y|ies)\\b|\\bcapability catalogs?\\b|" +
			"\\bcapability:(?:read|create|update|delete)\\b|" +
			"\\b(?:EffectiveCapabilities|ComponentCapabilities|CreateCapability|UpdateCapability|DeleteCapability|" +
			"ListCapabilities|GetCapability|UpsertCapability|CapabilityPatch|SetComponentCapability|ClearComponentCapability)\\b"),
		Replacement: "the component_type taxonomy (product classification) and the typed-slot guard " +
			"(system_slot_type, system_slot_product) for assignment; nothing replaces the catalog itself",
		Origin: "#626",
	},
	{
		// The routes: /capabilities, /capabilities/{id}, and the component-scoped
		// /components/{name}/capabilities[/{capability}] arc. The leading slash
		// keeps this from matching prose that happens to contain the bare word.
		Pattern:     regexp.MustCompile(`/capabilities\b`),
		Replacement: "no replacement: the routes are gone, not renamed",
		Origin:      "#626",
	}, {
		// The component reconciliation route and its generated command
		// (#1297): the want/told/is pivot is a block on every row of the
		// owner's properties read now. "Reconciliation" stays ordinary
		// vocabulary (the concept, the console panel); only the route's path
		// and the command are named.
		Pattern:     regexp.MustCompile(`/reconciliation\b|\breconciliation list\b`),
		Replacement: "the properties read (GET /components/{name}/properties, omniglass component property list), whose rows carry reconciliation",
		Origin:      "ADR-1297",
	}, {
		// Where things sit is a location (ADR-2030): the console and the docs
		// had drifted into place as a second noun for the same entity. Banned
		// as the bare word, the wire names it carried (place_template, the
		// rule fact, ?edit=place) with it, because the noun has too many
		// phrasings to list. Allow carries the English that keeps the word:
		// the idioms (in place, in its place, in-place, the one place, earns
		// its place, decimal places), the verb before its object or after a
		// modal, and "no binding places", where the identity verb is the
		// collection term. Placed and placement never match: the boundary sits after place.
		Pattern:     regexp.MustCompile(`(?i)\bplace_templates?\b|\bplaces?\b`),
		Replacement: "location (the entity: a location, the location card, a subtree of locations)",
		Origin:      "ADR-2030",
		Allow: regexp.MustCompile(`(?i)` +
			`\bin (?:the first |one |two |both |several |many |N |the same |the right |the wrong |its |their )?places?\b|\bin-place\b|` +
			`\bthe (?:one|only|same|first|last|right|wrong|second) place\b|` +
			`\b(?:earns?|earned|keeps?|kept|takes?|took|taking) (?:its |your |their |a |the )?place\b|` +
			`\bdecimal places?\b|\bN[- ]places?\b|\bre-places?\b|\bplaces? (?:to|for) [a-z]|` +
			`\b(?:to|can|may|will|must|would|should|you|we|they|who|which) place\b|` +
			`\bplaces? (?:a|an|one|its|it|them|the|each|every)\b|\bbindings? places\b`),
	}, {
		// Type has one meaning (ADR-2034): the catalog row that says what
		// kind of thing an instance is. Genus was a second word for that row
		// (the device-class genus, a top-level genus) and retires from every
		// operator surface. ADR titles keep it, and their anchors pass because
		// the scan strips link targets.
		Pattern:     regexp.MustCompile(`(?i)\bgenus\b|\bgenera\b`),
		Replacement: "type (the catalog row that says what kind of thing an instance is: a component type, a system type)",
		Origin:      "ADR-2034",
	}, {
		// The PDU's outlets are instances of one key (ADR-2877, #2891): the
		// four per-outlet property types were backfilled onto outlet-state and
		// retired.
		Pattern:     regexp.MustCompile(`outlet-[1-4]-state|outlet-N-state`),
		Replacement: "outlet-state at the outlet's instance (outlet-state[3])",
		Origin:      "ADR-2877",
	}, {
		// One command switches an outlet (ADR-2877, #2891): outlet-off and
		// outlet-on were rewritten onto set-outlet and deleted.
		Pattern:     regexp.MustCompile(`outlet-(?:off|on)`),
		Replacement: "set-outlet (params outlet and state: on, off or reboot)",
		Origin:      "ADR-2877",
	},

	// The rule model (ADR-3224, #3258): four catalogs split by tier, every
	// rule bound where it applies. The pre-split tables are named whole (the
	// word boundary keeps component_event_rule and calc_rule_input out of
	// reach); the standard-owned rule and its route retired into the system
	// event rule catalog and its bindings; a rule's selector and a calc
	// rule's owner kind retired into bindings and the catalog's tier. The
	// bare word selector stays legal: a driver's extraction selectors, a
	// view binding's entity selector and the preview's components are live.
	{
		// A catalog reference's kind (the console's drawer page) keeps the
		// spellings event_rule and calc_rule as JSON enum values, and an audit
		// row written before the rename keeps them as its resource: a live
		// value, not a table, so a quoted one passes.
		Pattern:     regexp.MustCompile(`\bevent_rule\b|\bcalc_rule\b`),
		Replacement: "component_event_rule, component_calc_rule or system_calc_rule: the catalog of the rule's tier",
		Origin:      "ADR-3224",
		Allow:       regexp.MustCompile(`"(?:event|calc)_rule"`),
	}, {
		// An audit row written before the rename keeps standard_rule as its
		// resource, a live stored value, so a quoted one passes.
		Pattern:     regexp.MustCompile(`(?i)\bstandard_rule\b|\bstandard[ -]rules?\b|/standards/[^\s/]+/[^\s/]+/rules\b`),
		Replacement: "system event rule (system_event_rule), bound to the standard; its routes are /system-event-rules and its bindings",
		Origin:      "ADR-3224",
		Allow:       regexp.MustCompile(`"standard_rule"`),
	}, {
		Pattern:     regexp.MustCompile("(?i)\\brules?(?:'s|s')? selectors?\\b|\\bcalc rules?(?:'s|s')? `?owner_kind`?"),
		Replacement: "a binding (a rule applies where a binding reaches it; a calc rule's tier is its catalog)",
		Origin:      "ADR-3224",
	},
}

// vocabularyAllowedFiles lists files (relative to DocsRoot) exempt from the
// banned-vocabulary lint: historical records where a retired term was true at
// the time it was written, and generated files whose fix belongs in the
// generator's source. The decision log's entries are their own files (#1095,
// #3118); vocabularyAllowed exempts those too.
var vocabularyAllowedFiles = map[string]bool{
	// Generated from internal/vocab, whose Formerly column names each retired word.
	filepath.Join("reference", "glossary.md"): true,
}

// isGeneratedCLIPage reports whether rel (relative to DocsRoot) is a page of the
// generated CLI reference: the index or one command group's page.
func isGeneratedCLIPage(rel string) bool {
	return strings.HasPrefix(rel, filepath.Join("reference", "cli")+string(filepath.Separator))
}

// vocabularyAllowed reports whether rel is exempt from the vocabulary lint and
// the existence lints that share its exemption: an allowlisted file, or a build
// log or decision log entry.
func vocabularyAllowed(rel string) bool {
	return vocabularyAllowedFiles[rel] || isFragmentFile(rel) || isGeneratedCLIPage(rel)
}

// operatorStrings are the non-docs files whose text reaches an OPERATOR: seed
// descriptions are upserted into catalogs at every boot and render verbatim
// on catalog pages and in API payloads, the console nav labels and hints are
// read on every page, and the README is the first thing a reader of the public
// repo sees. The docs lint cannot see any of them (DocsRoot is the content
// tree), which is how "intended datapoint" survived on a live console page
// through a whole vocabulary migration.
//
// Deliberately a short explicit list rather than a tree walk: the goal is the
// text an operator reads, not every identifier in the codebase. Renaming
// internal identifiers is a code change with its own ripple, not a lint.
var operatorStrings = []string{
	filepath.Join("..", "..", "internal", "seed", "event_types.yaml"),
	filepath.Join("..", "..", "internal", "seed", "property_types.yaml"),
	filepath.Join("..", "..", "internal", "seed", "metric_types.yaml"),
	filepath.Join("..", "..", "internal", "seed", "command_types.yaml"),
	filepath.Join("..", "..", "internal", "seed", "roles.yaml"),
	filepath.Join("..", "..", "web", "src", "lib", "nav.ts"),
	// The collection surfaces whose labels, confirms, and empty states an
	// operator reads on the component detail: exactly where "2 interfaces" and
	// "No interface declared yet" survived the #811 rename until the rollup's
	// screenshot pass caught them.
	filepath.Join("..", "..", "web", "src", "components", "ReachabilityPanel.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "endpointBlades.tsx"),
	filepath.Join("..", "..", "web", "src", "pages", "ComponentLeaf.tsx"),
	// The simulation surfaces, which show a profile's protocol surfaces.
	filepath.Join("..", "..", "web", "src", "pages", "Simulation.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "SimComponentDrawer.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "SimulationSection.tsx"),
	// The catalog pages' shared copy, where the retired word for a type
	// catalog row survived until ADR-2034.
	filepath.Join("..", "..", "web", "src", "lib", "catalog.ts"),
	// The product pages, whose create-form hint carried "genus" past the
	// ADR-2034 sweep because nothing scanned them.
	filepath.Join("..", "..", "web", "src", "lib", "products.ts"),
	filepath.Join("..", "..", "web", "src", "pages", "Products.tsx"),
	// The alarm and rule surfaces, where a rule's condition, an alarm's
	// condition and a system's incidents read until ADR-2038.
	filepath.Join("..", "..", "web", "src", "pages", "Rules.tsx"),
	filepath.Join("..", "..", "web", "src", "pages", "SystemZoom.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "AlarmsPanel.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "SnoozeButton.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "HealthHistory.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "OccurrenceList.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "OccurrenceRow.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "NotificationStatusPill.tsx"),
	filepath.Join("..", "..", "web", "src", "lib", "alarms.ts"),
	// The identity admin surfaces: user directory, user-group directory, and their
	// blade bodies. These pages carry the IAM vocabulary the console teaches
	// (user, person, machine, user group), so a drift back to "principal" appears
	// on a live admin page. Added once #2075 landed and left no identifier saying
	// principal, so the scan carries no pendingRename carve-out.
	filepath.Join("..", "..", "web", "src", "pages", "Users.tsx"),
	filepath.Join("..", "..", "web", "src", "pages", "UserDetail.tsx"),
	filepath.Join("..", "..", "web", "src", "pages", "Groups.tsx"),
	filepath.Join("..", "..", "web", "src", "pages", "GroupDetail.tsx"),
	filepath.Join("..", "..", "web", "src", "pages", "Roles.tsx"),
	filepath.Join("..", "..", "web", "src", "pages", "RoleDetail.tsx"),
	filepath.Join("..", "..", "web", "src", "pages", "Profile.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "RelationshipsPanel.tsx"),
	// The system and component words (#3789): these surfaces said room and device
	// for the system and the component until the sweep.
	filepath.Join("..", "..", "web", "src", "components", "AddComponentFlow.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "MembershipsField.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "SystemDetail.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "SimFaultChip.tsx"),
	filepath.Join("..", "..", "web", "src", "components", "SimFaultMenu.tsx"),
	filepath.Join("..", "..", "web", "src", "lib", "users.ts"),
	filepath.Join("..", "..", "web", "src", "lib", "groups.ts"),
	filepath.Join("..", "..", "README.md"),
	// The generated OpenAPI document carries every Huma operation and field
	// description (#451): the doc: tags flow to the spec, the CLI reference,
	// and the SPA types, so a retired noun here reaches operators through
	// three surfaces at once. Scanning the generated spec rather than the Go
	// source follows whatever produces the description.
	filepath.Join("..", "..", "api", "openapi.json"),
}

// ScanOperatorStrings applies the same denylist to the operator-visible text
// outside the docs tree. Reported separately from ScanVocabulary so a failure
// says which surface drifted.
func ScanOperatorStrings() ([]Finding, error) {
	var findings []Finding
	for _, path := range operatorStrings {
		b, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue // a seed file that has not been added yet is not a lint failure
		}
		if err != nil {
			return nil, err
		}
		for i, line := range strings.Split(string(b), "\n") {
			for _, text := range scanLine(line) {
				findings = append(findings, Finding{File: filepath.Base(path), Line: i + 1, Text: text})
			}
		}
	}
	return findings, nil
}

// Finding is one lint hit.
type Finding struct {
	File string // path relative to DocsRoot
	Line int    // 1-indexed
	Text string // what and why
}

// walkDocs yields every .md/.mdx file under DocsRoot as (relative path,
// content), then every entry file of the log fragment directories beside it
// (#1095), relative to DocsRoot (../decisions/<file>), so a lint that read the
// decision log when its entries sat in the page still reads every entry.
// processRoots are the process pages that left the site for the skills that run
// them (#3120): each skill's references/ directory, found beside DocsRoot so a
// test that points DocsRoot at a fixture walks none. They are hand-written prose
// that names make targets, commands, routes and retired words like any page, so
// the corpus lints read them too.
func processRoots() []string {
	// The adversarial-review catalog (its references/anti-patterns/) is left
	// out: each entry is a dated record of a bug, quoting the code and the
	// words of its day, as the decision log does.
	roots, _ := filepath.Glob(filepath.Join(DocsRoot, "..", "..", "..", "..", ".claude", "skills", "*", "references"))
	return roots
}

func walkDocs(fn func(rel string, content string) error) error {
	for _, root := range append(append([]string{DocsRoot}, fragmentRoots()...), processRoots()...) {
		if root != DocsRoot {
			if _, err := os.Stat(root); os.IsNotExist(err) {
				continue
			}
		}
		err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return err
			}
			if ext := filepath.Ext(path); ext != ".md" && ext != ".mdx" {
				return nil
			}
			if filepath.Base(filepath.Dir(path)) == "anti-patterns" {
				return nil
			}
			rel, err := filepath.Rel(DocsRoot, path)
			if err != nil {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return fn(rel, string(b))
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// generatedParamRow is a generated reference page's parameter table row naming
// the query parameter `state` (the alarm list's state filter, #2426). It is the
// one backticked `state` that is not the retired sample table, and it is
// emitted from the API, so it is allowed under reference/ only; prose and every
// other page still fail on it.
var generatedParamRow = regexp.MustCompile("^\\| `state` \\| ")

// generatedParamRowAllowed reports whether line, on page rel, is that row.
func generatedParamRowAllowed(rel, line string) bool {
	return strings.HasPrefix(rel, "reference"+string(filepath.Separator)) && generatedParamRow.MatchString(line)
}

// ScanVocabulary returns every banned-term hit in the docs content, excluding
// the allowlisted historical and generated files.
func ScanVocabulary() ([]Finding, error) {
	var findings []Finding
	err := walkDocs(func(rel, content string) error {
		if vocabularyAllowed(rel) {
			return nil
		}
		for i, line := range strings.Split(content, "\n") {
			if generatedParamRowAllowed(rel, line) {
				continue
			}
			for _, text := range scanLine(line) {
				findings = append(findings, Finding{File: rel, Line: i + 1, Text: text})
			}
		}
		return nil
	})
	if err != nil {
		return findings, err
	}
	tapeFindings, err := scanTapes()
	return append(findings, tapeFindings...), err
}

// isTapeProse reports whether a tape line is text a viewer reads or a command
// the demo types: a comment line or a Type line. Keywords like Set, Sleep and
// Output are settings, not prose, and are skipped.
func isTapeProse(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "#") || t == "Type" || strings.HasPrefix(t, "Type ") ||
		strings.HasPrefix(t, "Type@") || strings.HasPrefix(t, "Type`")
}

// scanTapes applies the denylist, with the same exemptions as pages, to the
// comment lines and Type strings of every tape under TapesRoot.
func scanTapes() ([]Finding, error) {
	paths, err := filepath.Glob(filepath.Join(TapesRoot, "*.tape"))
	if err != nil {
		return nil, err
	}
	var findings []Finding
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		for i, line := range strings.Split(string(b), "\n") {
			if !isTapeProse(line) {
				continue
			}
			for _, text := range scanLine(line) {
				findings = append(findings, Finding{File: filepath.Base(path), Line: i + 1, Text: text})
			}
		}
	}
	return findings, nil
}

// linkTarget matches a markdown link destination: the (...) of [text](dest).
// A destination is an address, not prose, and an ADR anchor slug is the ADR's
// own immutable historical title, so citing one must never trip the lint that
// retired the term the title contains.
// The inner alternation tolerates one level of nested parentheses, which real
// URLs do carry (a wiki link ending in "(disambiguation)"). A naive [^)]* stops
// at the first inner ")" and leaves a dangling tail that can look like prose.
var linkTarget = regexp.MustCompile(`\]\((?:[^()]|\([^()]*\))*\)`)

// retiringProse marks prose that names a retired term in order to RETIRE it,
// which is the one context where writing the dead word is the correct thing to
// do. Without this the denylist fires on the very sentences that teach the
// rename, and the cheapest way to green the build becomes deleting the
// explanation.
var retiringProse = regexp.MustCompile(`(?i)\b(retire[ds]?|retirement|was|were|old|former(ly)?|replaces?d?|supersed(e|es|ed)|no longer|instead of|renamed)\b`)

// retirementWindow is how far either side of a banned term the retirement
// marker must sit for the exemption to apply. Scoped rather than whole-line on
// purpose: a long line can easily mention some unrelated thing that "was
// replaced" while still making a current-tense claim about the retired term,
// and a whole-line escape would wave that through. Wide enough for the real
// phrasings ("the `field_definition` registry was replaced"), narrow enough
// that a clause about something else does not license it. Every real phrasing
// in the corpus puts the marker within ~25 characters ("replaces the old
// `field_definition`", "was `property_value`, built", "the former `field_value`
// store"), so 30 fits them all while a mention two clauses away does not reach.
const retirementWindow = 30

// nearRetirementMarker reports whether a retirement word sits within
// retirementWindow CHARACTERS of the match at byte offsets [start, end).
//
// The window is counted in runes, not bytes, so a multi-byte character near the
// boundary cannot split mid-rune and hand the matcher invalid UTF-8. The docs
// carry plenty of them (curly quotes, arrows), so this is a live concern rather
// than a theoretical one.
func nearRetirementMarker(prose string, start, end int) bool {
	before := []rune(prose[:start])
	if len(before) > retirementWindow {
		before = before[len(before)-retirementWindow:]
	}
	after := []rune(prose[end:])
	if len(after) > retirementWindow {
		after = after[:retirementWindow]
	}
	return retiringProse.MatchString(string(before)) || retiringProse.MatchString(string(after))
}

// scanLine returns one message per banned term found in a single line of docs
// prose, after the link-target and retirement-prose exemptions. Pure: no I/O,
// which is what makes the exemptions testable without a corpus.
//
// First match wins: the entries are ordered specific-before-generic, so a
// log_datapoint line reports the log_line lane rather than also reporting the
// generic datapoint entry, whose replacement text is wrong for it.
func scanLine(line string) []string {
	prose := linkTarget.ReplaceAllString(line, "")
	for _, term := range Banned {
		for _, loc := range term.Pattern.FindAllStringIndex(prose, -1) {
			if allowed(term.Allow, prose, loc) {
				continue // the English that keeps the word
			}
			if nearRetirementMarker(prose, loc[0], loc[1]) {
				continue // named in order to retire it
			}
			return []string{prose[loc[0]:loc[1]] + " is retired (" + term.Origin + "); write " + term.Replacement}
		}
	}
	return nil
}

// Matches reports whether text uses the term the way the docs lint would
// flag it: a match outside the entry's Allow phrasings. Callers outside the
// docs (an operator surface linted by its own test) use this rather than
// Pattern directly, so the English the entry keeps stays kept everywhere.
func (b BannedTerm) Matches(text string) bool {
	for _, loc := range b.Pattern.FindAllStringIndex(text, -1) {
		if !allowed(b.Allow, text, loc) {
			return true
		}
	}
	return false
}

// allowed reports whether the match at loc lies wholly inside a match of
// allow, the entry's phrasings that keep the word. A nil allow keeps nothing.
func allowed(allow *regexp.Regexp, prose string, loc []int) bool {
	if allow == nil {
		return false
	}
	for _, a := range allow.FindAllStringIndex(prose, -1) {
		if a[0] <= loc[0] && loc[1] <= a[1] {
			return true
		}
	}
	return false
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return n
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// cliBlankFlag matches a generated CLI-reference flag row whose Description
// cell is empty: `| `--flag` | type | default |  |`. The reference is fully
// generated (cmd/docsgen), so a blank cell is always a missing `doc:` struct
// tag on the Huma input field the flag renders from.
var cliBlankFlag = regexp.MustCompile("^\\| `--[^`]+` \\|.*\\| *\\|$")

// ScanCLIReference walks the generated CLI reference for flag rows with an
// empty Description cell (#472). The reference is the one doc artifact the
// drift audit found accurate because it is generated; this lint keeps the
// generation from quietly publishing undocumented flags when an input struct
// gains a field without a doc tag.
func ScanCLIReference() ([]Finding, error) {
	pages, err := filepath.Glob(filepath.Join(DocsRoot, "reference", "cli", "*.md"))
	if err != nil {
		return nil, err
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("no CLI reference pages under %s", filepath.Join(DocsRoot, "reference", "cli"))
	}
	var findings []Finding
	for _, page := range pages {
		raw, err := os.ReadFile(page)
		if err != nil {
			return nil, err
		}
		rel, _ := filepath.Rel(DocsRoot, page)
		for i, line := range strings.Split(string(raw), "\n") {
			if cliBlankFlag.MatchString(line) {
				flag := line[2 : strings.Index(line, "` |")+1]
				findings = append(findings, Finding{File: rel, Line: i + 1, Text: "flag " + flag + " has an empty Description cell: add a doc tag to its Huma input field and re-run make gen"})
			}
		}
	}
	return findings, nil
}
