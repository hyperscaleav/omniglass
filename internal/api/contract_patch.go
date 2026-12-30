package api

import (
	"encoding/json"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/updatemask"
)

// contractPatchBody is the partial write of one contract line, the same for a
// property and a metric on every classifier (#4208). The PUT beside it writes
// the whole line.
type contractPatchBody struct {
	UpdateMask   []string `json:"update_mask,omitempty" doc:"Which fields this write changes (AIP-134). Omit it and the fields present in the body change and nothing else; name a field here to write it even when the body leaves it empty, which clears it; send [\"*\"] to replace both"`
	DefaultValue any      `json:"default_value,omitempty" doc:"The contract default, validated against the data_type; name default_value in update_mask with no value here to clear it"`
	Required     *bool    `json:"required,omitempty" doc:"Whether an instance must carry it"`
}

// contractPatch reads the body into the fields it writes and their values. A
// value for a field the write does not name is dropped before it is judged.
func contractPatch(body contractPatchBody) (updatemask.Fields, json.RawMessage, bool, error) {
	patch, err := updatemask.Resolve(body.UpdateMask, storage.ContractPatchFields, updatemask.Fields{
		storage.ContractFieldDefault:  body.DefaultValue != nil,
		storage.ContractFieldRequired: body.Required != nil,
	})
	if err != nil {
		return nil, nil, false, huma.Error422UnprocessableEntity(err.Error())
	}
	value := body.DefaultValue
	if !patch.Has(storage.ContractFieldDefault) {
		value = nil
	}
	def, err := encodePropertyJSON(value, "default_value")
	if err != nil {
		return nil, nil, false, err
	}
	return patch, def, body.Required != nil && *body.Required, nil
}
