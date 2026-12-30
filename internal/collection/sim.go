package collection

import (
	"errors"
	"slices"
	"time"
)

// The simulator's wire. A simulator runs beside an outpost and authenticates
// with that outpost's credential, so it rides the outpost's subject grant: it may
// ask for the devices behind its own outpost and report hits on them, never
// another outpost's.
const (
	// SimlistWildcard / SimHitWildcard are the server-side subscriptions.
	SimlistWildcard = subjectPrefix + "simlist.*"
	SimHitWildcard  = subjectPrefix + "simhit.*"
)

// SimlistSubject is where a simulator requests the devices to serve
// (request-reply, answered into the outpost's inbox like the worklist).
func SimlistSubject(outpost string) string { return subjectPrefix + "simlist." + outpost }

// SimHitSubject is where a simulator publishes batches of hits.
func SimHitSubject(outpost string) string { return subjectPrefix + "simhit." + outpost }

// SimopSubject is where the server asks the simulator beside an outpost to run
// an operation an operator fired from the console (request-reply, the
// server requesting). The simulator subscribes with the outpost's grant and
// answers each request once.
func SimopSubject(outpost string) string { return subjectPrefix + "simop." + outpost }

// ErrNoSimulator is the answer to an operation when no simulator beside the
// outpost is listening (or none answered in time).
var ErrNoSimulator = errors.New("no simulator answered")

// SimOperation is one operation fired at a simulated device: an HTTP call
// (Method, Path, Body), a command line (Command, on the interface Protocol),
// or an SNMP get (OID).
type SimOperation struct {
	ComponentID string `json:"component_id"`
	Kind        string `json:"kind"`
	Method      string `json:"method,omitempty"`
	Path        string `json:"path,omitempty"`
	Body        string `json:"body,omitempty"`
	Command     string `json:"command,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	OID         string `json:"oid,omitempty"`
}

// SimOperationResult is the simulated device's answer.
type SimOperationResult struct {
	Status    int    `json:"status,omitempty"`
	Body      string `json:"body"`
	Truncated bool   `json:"truncated,omitempty"`
	Error     string `json:"error,omitempty"`
	TookMs    int64  `json:"took_ms"`
}

// SimCapabilities is what a simulator can do where it runs: whether it may
// bind ports below 1024, whether it holds NET_ADMIN (for firewall-backed
// truthful ping and impairments), and the lift applied to its ports below 1024.
type SimCapabilities struct {
	LowPorts   bool `json:"low_ports"`
	NetAdmin   bool `json:"net_admin"`
	PortOffset int  `json:"port_offset"`
}

// SimlistRequest opens every pull, so the server always knows the
// simulator's current capabilities.
type SimlistRequest struct {
	Capabilities SimCapabilities `json:"capabilities"`
	// Pushers are the services the simulator runs that only push their data
	// (#3633), by component name. They hold no endpoint, so the list of
	// components to serve never names them; the server answers what is broken
	// on each.
	Pushers []string `json:"pushers,omitempty"`
}

// SimComponent is one component the simulator may serve: a component with an
// endpoint placed on the outpost, its product (whose name selects the
// simulator profile), and the host its endpoints target.
type SimComponent struct {
	ComponentID string `json:"component_id"`
	Name        string `json:"name"`
	Product     string `json:"product"`
	Address     string `json:"address"`
	// Impairment is what the operator has broken on the device, if anything.
	Impairment *SimImpairment `json:"impairment,omitempty"`
	// Webhook is where the simulated device posts its webhooks, for a
	// device whose component holds a webhook endpoint (ADR-1370): the
	// simulator plays the external service, so it holds what that service
	// would, the endpoint's path (its token) and the secret it signs with.
	// Handed out only by a lab-marked database, only for a component in the
	// simulated block, and only on this list; never an outpost's worklist.
	Webhook *SimWebhook `json:"webhook,omitempty"`
	// PoweredBy are the outlets the component's power cords name
	// (#2915): the simulator darkens it while every one is off and for its
	// boot delay after one comes back on.
	PoweredBy []SimPowerFeed `json:"powered_by,omitempty"`
}

// SimPowerFeed is one outlet that powers a simulated component: the component
// id of the power source and the outlet as the source numbers it.
type SimPowerFeed struct {
	Source string `json:"source"`
	Outlet string `json:"outlet"`
}

// SimWebhook is a simulated device's webhook subscription: the path on the
// server it posts to (the simulator prefixes the server URL it already
// reaches), and how each post is signed, as the device's own subscribe
// route takes it (scheme hmac, token, basic or none; secret the hmac key,
// the token, or user:password).
type SimWebhook struct {
	Path   string `json:"path"`
	Scheme string `json:"scheme"`
	Secret string `json:"secret,omitempty"`
	// Identities are the values bound on the endpoint's component (#1747):
	// a platform account's room ids, each bound to the system it stands
	// for. The simulator adds each to the service through its profile's
	// provision route, so the service's reports name every bound room.
	Identities []string `json:"identities,omitempty"`
}

// SimImpairment is what is wrong with a simulated device: unplugged (dark
// on every protocol), or a degraded link, which sim/impair applies; and the
// named faults planted inside it (#3175), which the simulator holds as pins.
type SimImpairment struct {
	Unplugged bool                `json:"unplugged"`
	LatencyMs int                 `json:"latency_ms"`
	JitterMs  int                 `json:"jitter_ms"`
	LossPct   float64             `json:"loss_pct"`
	RateKbit  int                 `json:"rate_kbit"`
	Faults    []SimComponentFault `json:"faults,omitempty"`
}

// SimComponentFault is one named fault planted inside a simulated device: its
// name as its family declares it, and the input it is on (empty: the selected
// one).
type SimComponentFault struct {
	Name  string `json:"name"`
	Input string `json:"input,omitempty"`
}

// SimImpairmentStatus is the simulator's account of impairments: whether it
// can apply them at all (and why not), the last apply's error, and the
// devices it currently impairs.
type SimImpairmentStatus struct {
	Available bool     `json:"available"`
	Reason    string   `json:"reason,omitempty"`
	Error     string   `json:"error,omitempty"`
	Impaired  []string `json:"impaired,omitempty"`
}

// SimlistReply is the server's answer: every candidate device on the outpost.
// The simulator serves those it has a profile and a local address for.
type SimlistReply struct {
	Components []SimComponent `json:"devices"`
	// Pushers is what an operator has broken on the services the request
	// named, by component name; a healthy one is left out.
	Pushers map[string]SimImpairment `json:"pushers,omitempty"`
	// Meetings is the meetings people started by hand (#4301), in every
	// simulated room, within SimMeetingWindow.
	Meetings []SimMeeting `json:"meetings,omitempty"`
}

// SimMeetingWindow is how far back a simulator is handed the meetings people
// started: past the furthest a simulated component reads its room's calendar (the
// last meeting, 8 days), so none it has cut comes back in what they read.
const SimMeetingWindow = 9 * 24 * time.Hour

// SimMeeting is a meeting a person started in a simulated room, on the
// simulated world's clock: the room as the world names it, how the meeting came
// to be (booked or walk-in), who is in it and when it runs.
type SimMeeting struct {
	Site      string    `json:"site"`
	Building  string    `json:"building"`
	Room      string    `json:"room"`
	Origin    string    `json:"origin"`
	Attendees int       `json:"attendees"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
}

// simProtocols are the protocols a simulated device reports a hit by: the
// profile schema's interface protocols, less icmp (the kernel answers it, so
// the simulator sees no request) and https (the schema allows it, but no face
// serves it: https is http with tls, and reports as http). Two tests hold the
// list, one to the schema's list and one to the simulator's own sources (every
// protocol its hit emitters name and its binder serves), so a protocol the
// simulator gains cannot be dropped by a hub that was never told (#1366).
var simProtocols = []string{"http", "snmp", "ssh", "telnet", "tcp", "udp", "websocket"}

// SimProtocols is the protocols a simulated device reports a hit by, a fresh
// slice.
func SimProtocols() []string { return slices.Clone(simProtocols) }

// IsSimProtocol reports a protocol a simulated device reports a hit by. The
// hub counts only these, so a hit naming anything else is rejected rather
// than becoming a new key in its tally.
func IsSimProtocol(p string) bool { return slices.Contains(simProtocols, p) }

// SimProtocolOf is the simulator protocol an outpost's transport reaches a
// simulated device as, so a lab can reconcile what the outpost dialed against
// what the device saw: a TLS transport reports as its plain one (the device
// serves the bytes, the handshake included, on the plain face's counters).
// icmp has none, since the kernel answers it, and neither has a push
// transport, which no outpost dials.
func SimProtocolOf(transport string) (string, bool) {
	switch transport {
	case "https":
		return "http", true
	case "wss":
		return "websocket", true
	case "tls":
		return "tcp", true
	}
	if IsSimProtocol(transport) {
		return transport, true
	}
	return "", false
}

// SimHit is one request a simulated device answered.
type SimHit struct {
	ComponentID string    `json:"component_id"`
	Protocol    string    `json:"protocol"`
	Method      string    `json:"method,omitempty"`
	Path        string    `json:"path,omitempty"`
	Port        int       `json:"port,omitempty"`
	Status      int       `json:"status,omitempty"`
	At          time.Time `json:"at"`
}

// SimHitBatch carries the hits a simulator saw since its last publish, and
// the devices it is serving now.
type SimHitBatch struct {
	Serving     []string             `json:"serving"`
	Hits        []SimHit             `json:"hits"`
	Impairments *SimImpairmentStatus `json:"impairments,omitempty"`
	// Faults is each device's settable state paths held off their defaults
	// (a display powered off), by component id: the whole account every
	// batch, so a device missing from it holds none (#2462).
	Faults map[string][]SimFault `json:"faults,omitempty"`
}

// SimFault is one state path a simulated device holds off its profile's
// default, values as text.
type SimFault struct {
	Path    string `json:"path"`
	Value   string `json:"value"`
	Default string `json:"default"`
}
