package storage

import (
	"encoding/json"

	"github.com/hyperscaleav/omniglass/internal/updatemask"
)

// A contract line (a property or a metric a product, standard or location type
// declares) has two fields a write can change. A spec with a nil Patch writes
// the whole line and declares it when it is not there. One with a Patch changes
// only the fields it names, on a line that must already be declared, so a save
// from an old page cannot write back what the person never changed (#4208).
const (
	ContractFieldDefault  = "default_value"
	ContractFieldRequired = "required"
)

// ContractPatchFields is every field a partial write of a contract line takes.
var ContractPatchFields = []string{ContractFieldDefault, ContractFieldRequired}

// contractLineLock holds the line a partial write reads until it has written it,
// so two of them on one line cannot each put back the other's field.
func contractLineLock(patch updatemask.Fields) string {
	if patch == nil {
		return ""
	}
	return " for update"
}

// keepContractFields puts the stored value back into each field the partial
// write does not name.
func keepContractFields(patch updatemask.Fields, priorDefault json.RawMessage, priorRequired bool, def *json.RawMessage, required *bool) {
	if !patch.Has(ContractFieldDefault) {
		*def = priorDefault
	}
	if !patch.Has(ContractFieldRequired) {
		*required = priorRequired
	}
}
