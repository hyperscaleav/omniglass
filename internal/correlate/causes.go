package correlate

import (
	"encoding/json"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
)

// The values a defined cause reads. Each is a shipped property type.
const (
	ReachableKey = probekeys.EndpointReachable
	LinkKey      = "link-state"
	OutletKey    = "outlet-state"
	SignalKey    = "signal-state"
)

// The types of relationship a cause travels along, by their catalog names.
const (
	alongConnection = "connection"
	alongPower      = "power"
	alongHost       = "host"
	alongSignal     = "signal"
)

// Cause is one way an open alarm on a component can cause an alarm on a
// component that depends on it.
type Cause struct {
	// Key is the value the cause's rule reads.
	Key string `json:"key"`
	// Along is the types of relationship it travels along.
	Along []string `json:"along"`
	// OnInstance is whether it reaches only what is on the instance the alarm
	// is about: the port, or the outlet. Any other cause needs an alarm at a
	// level that takes its component out.
	OnInstance bool `json:"on_instance"`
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
	{Key: ReachableKey, Along: []string{alongConnection, alongPower, alongHost}, Causes: ReachableKey,
		Says: "a component stops answering", Then: "a component that depends on it stops answering"},
	{Key: LinkKey, Along: []string{alongConnection}, OnInstance: true, Causes: ReachableKey,
		Says: "a switch port goes dark", Then: "the component plugged into that port stops answering"},
	{Key: OutletKey, Along: []string{alongPower}, OnInstance: true, Causes: ReachableKey,
		Says: "a power outlet is off", Then: "the component that outlet powers stops answering"},
	{Key: ReachableKey, Along: []string{alongSignal}, Causes: SignalKey,
		Says: "a component stops answering", Then: "a component it feeds has no signal"},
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
