package api_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// A reference carries BOTH forms: the uuid is the canonical handle and the name
// is the label a human reads. A body carrying only one is the defect this guards.
//
// Only the id would force every client to fetch a second collection and join by
// hand to render a label, which is what the console did before. Only the name
// would hide the stable handle, which is what a response briefly did after
// ADR-0053 and is the reason that ADR is superseded. Both, uniformly, so there is
// no rule about which references are interesting enough to label.
//
// This is checked against the generated OpenAPI rather than in prose because the
// failure is invisible at runtime: a body missing one half still serves 200s, and
// the cost only lands in whoever consumes it.

// referenceFields maps a uuid field to the name field that must accompany it, per
// response schema. A schema listed here must carry both.
//
// The catalog references join the fleet references here now that every catalog
// has a uuid primary key and a renameable `name` (epic #262, ADR-0062). A product,
// a vendor, a driver, a standard, and their parents are addressed the same way an
// fleet entity is: the id is the handle, the name is the label, and a response
// carries both.
var referenceFields = map[string]string{
	"parent_id":          "parent",
	"location_id":        "location",
	"system_id":          "system",
	"owner_id":           "owner_name",
	"component_id":       "component",
	"served_by_id":       "served_by",
	"feeder_id":          "feeder",
	"raised_by_rule_id":  "raised_by_rule",
	"outpost_id":         "outpost",
	"source_id":          "source_name",
	"product_id":         "product",
	"parent_product_id":  "parent_product",
	"component_type_id":  "component_type",
	"system_type_id":     "system_type",
	"vendor_id":          "vendor",
	"driver_id":          "driver",
	"issuer_id":          "issuer",
	"standard_id":        "standard",
	"parent_standard_id": "parent_standard",
	"property_type_id":   "property_type_name",
	"metric_type_id":     "metric_type_name",
	"event_type_id":      "event_type_name",
	"location_type_id":   "location_type",
	"secret_type_id":     "secret_type",
	// A notification target's bound credential (#618), by name beside its uuid.
	"secret_id": "secret",
	// A rule binding's point (#3257): a product, component, standard or
	// system, by name beside its uuid.
	"point_id": "point_name",
	// A dependency edge's upstream component (#1648), by name beside its uuid.
	"upstream_id": "upstream",
	// A relationship's downstream (#3632), by name beside its uuid.
	"downstream_id": "downstream",
	// A person target's group or person (#1341), by name beside its uuid.
	"user_group_id": "user_group",
	// An action rule's notification type (#618), by name beside its uuid.
	"notification_type_id": "notification_type",
	// A calc rule's input names the property or metric it reads as `key`, the
	// sample-key vocabulary, beside the uuid the rule holds it by (#1018).
	"key_id": "key",
	// The calc rule that writes a key (#1019), by name beside its uuid.
	"rule_id": "rule",
	// An inherited grant's source group (#1135), by name beside its uuid.
	"group_id": "group",
	// Who a correlation rule's preview says is told (#4197), by username beside the
	// uuid, and neither when the reader may not see who.
	"recipient_id": "recipient",
}

// catalogNameRefs is the reverse direction: a response that names a renameable
// catalog by its handle must ALSO carry the uuid, so a name-only reference (which
// the forward `*_id` scan cannot see, because there is no id field to trip on)
// cannot slip through. Keyed by the NAME field, valued by the id field it requires.
// Only unambiguous catalog-name fields belong here. An endpoint's `transport`
// is deliberately absent: transports are a code registry (ADR-0073) with no
// uuid to pair, so the name alone IS the stable handle.
var catalogNameRefs = map[string]string{
	"location_type":      "location_type_id",
	"secret_type":        "secret_type_id",
	"property_type_name": "property_type_id",
	"metric_type_name":   "metric_type_id",
}

// reverseNameOnlyOK exempts a specific `Schema.field` from the reverse check: a
// diagnostic BFF row that carries a catalog name for display where the id would
// be dead weight. Empty today: the one exemption it held (the reachability
// row's interface_type) retired with the interface_type catalog (ADR-0073).
var reverseNameOnlyOK = map[string]bool{}

// Schemas where a *_id field addresses something with no name to pair it with.
// Each entry is a real decision: if the target has a name, carry the name too.
var idOnlyIsCorrect = map[string]string{
	"standard_connection_id": "a connection a standard declares has no name: its two ends say what it is, and the row carries both (#3809)",
	"relationship_id":        "a relationship has no name: its type and its two ends say what it is (#3633)",
	"resource_id":            "an audit row's target is polymorphic and may since have been deleted",
	"binding_id":             "a rule binding has no name: its address is its point (product:<name>, component:<name>, transport:<name>), which the binding's own body carries",
	"here_binding_id":        "the binding at the point read has no name of its own: its point is the entity the read is made at (#3257)",
	"value_id":               "a stored property value has no name, only the property it answers",
	"endpoint_id":            "an endpoint's name is unique only within its component: a body carries it beside the component, and the two are its address, <component>/<name> (#1133)",
	"user_id":                "a user's identifier is per kind (a username, a machine user's name), so a body carries it in a kind-specific field, never a generic name pair",
	"scope_id":               "a scope root is a uuid handle on a subtree",
	"target_id":              "an impersonation target is a user, as above",
	"outpost_id":             "an outpost is addressed by its enrollment identity, which is its primary key",
	"caused_event_id":        "an event is addressed by its bigint id; an occurrence has no name handle",
	"settled_event_id":       "an event is addressed by its bigint id; an occurrence has no name handle",
	"batch_id":               "a batch is not an entity: the id is the provenance handle a batch create stamps into its audit rows, with no name to pair it with",
	"correlation_id":         "a freeform string that threads related log lines and events, not a reference to a named entity",
}

// References exempt from the both-forms rule, each for a reason of its own.
// The nine component-classification catalogs used to live here, back when their
// name WAS their primary key; epic #262 gave each a uuid key and a renameable
// name, so they moved into referenceFields and now carry both like any reference.
// What remains is a set of row ids that address rows with no separate name of
// their own (an alarm, an event, an audit row, a rule, a contract line, a slot,
// a tag binding's key).
var exemptRefs = map[string]bool{
	"role_id": true, "alarm_id": true, "derived_by_rule_id": true,
	"event_id": true, "audit_id": true, "source_rule_id": true,
	"product_property_id": true, "tag_id": true,
}

func TestReferencesCarryBothForms(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	if len(doc.Components.Schemas) == 0 {
		t.Fatal("no schemas in the spec: this test would pass vacuously")
	}

	checked := 0
	for name, sch := range doc.Components.Schemas {
		// Input bodies take ONE field per reference, accepting either form, so the
		// pairing rule is about responses.
		if strings.HasSuffix(name, "InputBody") {
			continue
		}
		for field := range sch.Properties {
			if field == "id" || !strings.HasSuffix(field, "_id") {
				continue
			}
			if exemptRefs[field] {
				continue
			}
			if _, ok := idOnlyIsCorrect[field]; ok {
				continue
			}
			pair, ok := referenceFields[field]
			if !ok {
				t.Errorf("%s.%s: unknown reference field. Either pair it with a name in "+
					"referenceFields, or record why an id alone is correct in idOnlyIsCorrect.", name, field)
				continue
			}
			checked++
			// A property's name appears as `property_type_name` on the contract and value
			// bodies, but as `key` on the telemetry bodies (the event log), the
			// sample-key vocabulary. The event log types its rows by `event_type_id`
			// and carries the event_type name as `key` the same way. Accept `key` as the
			// name pair for either.
			if field == "property_type_id" || field == "event_type_id" {
				if _, hasKey := sch.Properties["key"]; hasKey {
					continue
				}
			}
			// The system event log names a row's owner by name as `owner` (the
			// mixed-owner read, #793) and by uuid as `owner_id` (#951).
			if field == "owner_id" {
				if _, hasOwner := sch.Properties["owner"]; hasOwner {
					continue
				}
			}
			if _, has := sch.Properties[pair]; !has {
				t.Errorf("%s carries %q but not %q: a reference carries both, the id as the handle "+
					"and the name as the label", name, field, pair)
			}
		}
		// Reverse direction: a name-only catalog reference has no `*_id` field to
		// trip the forward scan, so check the curated catalog-name fields directly.
		for nameField, idField := range catalogNameRefs {
			if _, hasName := sch.Properties[nameField]; !hasName {
				continue
			}
			if reverseNameOnlyOK[name+"."+nameField] {
				continue
			}
			checked++
			if _, hasID := sch.Properties[idField]; !hasID {
				t.Errorf("%s carries the catalog name %q but not %q: a catalog reference carries both, "+
					"the name as the label and the id as the stable handle", name, nameField, idField)
			}
		}
	}
	if checked == 0 {
		t.Error("no reference pairs were checked, so this test proved nothing")
	}
}
