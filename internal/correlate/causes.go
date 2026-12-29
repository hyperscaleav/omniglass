package correlate

import (
	"encoding/json"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/connection"
)

// The values a defined cause reads. Each is a shipped property type.
const (
	ReachableKey = probekeys.EndpointReachable
	LinkKey      = "link-state"
	SignalKey    = "signal-state"
)

// Cause is one way an open alarm on a component can cause an alarm on a
// component that depends on it.
type Cause struct {
	// Key is the value the cause's rule reads.
	Key string `json:"key"`
	// Protocols is what one component depends on another for along which it
	// travels, as the connection protocols: the walk reads them and the docs
	// show them. A cable that controls a display is a protocol no cause names,
	// so it explains nothing (#3752).
	Protocols []string `json:"along"`
	// OnPort is whether it reaches only what is plugged into the port the
	// alarm is about. Any other cause needs an alarm at a level that takes
	// its component out.
	OnPort bool `json:"on_port"`
	// Causes is the value the caused alarm's rule reads.
	Causes string `json:"causes"`
	// Says and Then are the two ends in words, for the docs.
	Says string `json:"says"`
	Then string `json:"then"`
}

// Causes is every defined cause (ADR-3737). Where none fits, an alarm stands
// alone and people are told. Storage reads the same list (causeRowsSQL), and
// the docs table is made from it (make gen).
var Causes = []Cause{
	{Key: ReachableKey, Causes: ReachableKey,
		Protocols: []string{connection.ProtocolNetwork, connection.ProtocolACPower, connection.ProtocolHost},
		Says:      "a component stops answering", Then: "a component that depends on it stops answering"},
	{Key: LinkKey, OnPort: true, Causes: ReachableKey,
		Protocols: []string{connection.ProtocolNetwork},
		Says:      "a switch port goes dark", Then: "the component plugged into that port stops answering"},
	{Key: ReachableKey, Causes: SignalKey,
		Protocols: []string{connection.ProtocolVideo, connection.ProtocolAudio},
		Says:      "a component stops answering", Then: "a component it feeds has no signal"},
}

// NoticeGap is how long before its cause an alarm may open and still be caused
// by it. A display can be noticed before the switch that took it down. One
// that opened longer ago than this had already failed for another reason.
const NoticeGap = 5 * time.Minute

// FactsJSON is the defined causes as the docs read them
// (docs/src/generated/causes.json).
func FactsJSON() ([]byte, error) {
	out, err := json.MarshalIndent(struct {
		Causes           []Cause `json:"causes"`
		NoticeGapMinutes int     `json:"notice_gap_minutes"`
	}{Causes, int(NoticeGap / time.Minute)}, "", "  ")
	return append(out, '\n'), err
}
