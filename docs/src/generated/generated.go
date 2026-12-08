// Package generated carries the generated artifacts the server reads at run
// time, so the binary embeds the committed file instead of a copy.
package generated

import _ "embed"

// UnitCostsJSON is unitcosts.json, the capacity model's unit-cost table
// (cmd/capacitygen).
//
//go:embed unitcosts.json
var UnitCostsJSON []byte

// StandardLoadsJSON is standardloads.json, each lab standard's estimated
// load per system, which the sizing route reads a mix of standards by
// (cmd/capacitygen).
//
//go:embed standardloads.json
var StandardLoadsJSON []byte
