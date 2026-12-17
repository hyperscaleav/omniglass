package collection

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/driver"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
)

// The canonical reachability sample names the tcp probe emits, declared once
// in probekeys (which the calc rule check also reads). They are seeded
// metric_types (internal/seed/metric_types.yaml); the ingest
// consumer's reject-not-project drops any name absent from that catalog.
const (
	SignalTCPOpen        = probekeys.TCPOpen
	SignalTCPConnectTime = probekeys.TCPConnectTime
	SignalICMPReachable  = probekeys.ICMPReachable
	SignalICMPRTTAvg     = probekeys.ICMPRTTAvg
)

// defaultTCPTimeout bounds a connect attempt when the task sets none.
const defaultTCPTimeout = 5 * time.Second

// defaultICMPTimeout / defaultICMPCount bound a ping attempt when the task sets
// neither: one echo, a two-second window.
const (
	defaultICMPTimeout = 2 * time.Second
	defaultICMPCount   = 1
)

// Sample is one observation produced by a probe or computed by the outpost: a
// canonical name, a value, a timestamp, and labels. A metric rides Value (float);
// a state verdict (endpoint-reachable) rides Text with IsText set, so the same
// list carries both to buildBatch, which maps a text sample to the proto
// string_value and a metric to double_value. Labels (the reason) are not
// persisted yet, but the probe still produces them.
type Sample struct {
	Name string
	// Instance is a driver emit's authored instance (#1252, `name[instance]`),
	// which the batch carries on the wire; empty for the key's own value.
	Instance string
	Value    float64
	Text     string
	IsText   bool
	TS       time.Time
	Labels   map[string]string
	// Lane is "event" or "log" for a driver's event or log line (#1145),
	// where Text is the message; empty for a metric or a property, which
	// IsText tells apart. Attributes is an event's payload or a log line's
	// attributes (a JSON object); Severity (canonical), Facility and Source
	// are a log line's.
	Lane       string
	Attributes json.RawMessage
	Severity   string
	Facility   string
	Source     string
	// Clamped marks a payload time past the clamp window ahead of arrival,
	// landed at arrival instead (#1145): the outpost says so in its self-log.
	Clamped bool
	// Emit is a driver emit's index in its function, which tells apart two
	// that share a name in a plain poll's change memory.
	Emit int
	// Record and Identity are the driver record the sample came from
	// (#1386): its index in the function's records and the identity it
	// read, which the batch carries on the wire. A log line carries it too
	// (#3739), none when its record's identity did not resolve.
	Record   int
	Identity *driver.Identity
	// Rows is a complete table read's (Lane driver.LaneTable, #2886): the
	// instance of every row it saw, which the batch carries as its group's
	// table read, never as a sample.
	Rows []string
}

// WireIdentity is a sample's identity as the wire carries it (#1386): nil
// when it carries none, so an unidentified sample encodes as it always did.
// The outpost's batch builder and the webhook's both use it.
func WireIdentity(id *driver.Identity) *ogv1.Identity {
	if id == nil {
		return nil
	}
	return &ogv1.Identity{Key: id.Key, Value: id.Value}
}

// FromEmitted maps one interpreted driver emit to the sample a batch carries.
func FromEmitted(e driver.Emitted) Sample {
	s := Sample{Name: e.Name, Instance: e.Instance, Value: e.Value, Text: e.Text, IsText: e.IsText, TS: e.TS, Clamped: e.Clamped, Emit: e.Emit,
		Record: e.Record, Identity: e.Identity}
	if e.Lane == driver.LaneEvent || e.Lane == driver.LaneLog {
		s.Lane, s.Attributes, s.Severity, s.Facility, s.Source = e.Lane, e.Attributes, e.Severity, e.Facility, e.Source
	}
	if e.Lane == driver.LaneTable || e.Lane == driver.LaneRecordRead {
		s.Lane, s.Rows = e.Lane, e.Rows
	}
	return s
}

// TCPTask is the parsed tcp reachability unit an outpost runs: the dial target
// (host:port) and the connect timeout. The outpost builds it from a worklist task's
// interface params.
type TCPTask struct {
	Target  string
	Timeout time.Duration
}

// ICMPTask is the parsed icmp (ping) reachability unit an outpost runs: the echo
// target (host or IP), how many echoes to send, and the per-run timeout. The
// outpost builds it from a worklist task's interface params.
type ICMPTask struct {
	Target  string
	Count   int
	Timeout time.Duration
}

// Runner runs an outpost's collection tasks against injected probe primitives. It
// assigns NO component identity: produced samples carry only the measurement,
// and the owning component is bound server-side at ingest from the task's
// interface. Checkpoint 3 wired the tcp probe; checkpoint 4 adds the icmp probe;
// http/snmp extend it further.
type Runner struct {
	TCP  TCPDialer
	Ping Pinger
	HTTP HTTPProber
	SSH  SSHProber
	SNMP SNMPGetter
	// SNMPWalk walks an snmp poll's table (#2853).
	SNMPWalk SNMPWalker
	Line     LineExchanger
	// Telnet is the telnet reachability probe (#1033).
	Telnet TelnetProbe
	// TLS is the tls reachability probe (#1035).
	TLS TLSProber
	// HTTPFetch sends a driver's http and https requests, its polls' and
	// its commands' (#902).
	HTTPFetch HTTPFetcher
	// walks holds each endpoint for its one running snmp walk (#2853).
	walks endpointHolds
}

// CollectTCP runs one tcp task and returns its samples. A tcp probe always
// emits tcp-open (open or closed, a property) carrying the verdict reason as a label,
// and emits tcp-connect-time (ms) ONLY when open (absent when closed). A failed
// connect is data, not an error; err is returned only when the target could not
// be attempted (an unresolved host), so the caller skips the task rather than
// recording a false down.
func (r *Runner) CollectTCP(ctx context.Context, t TCPTask) ([]Sample, error) {
	if t.Target == "" {
		return nil, fmt.Errorf("collection: tcp task: empty target")
	}
	timeout := t.Timeout
	if timeout <= 0 {
		timeout = defaultTCPTimeout
	}
	connectMS, reach, err := r.TCP.Dial(ctx, t.Target, timeout)
	if err != nil {
		return nil, fmt.Errorf("collection: tcp dial %s: %w", t.Target, err)
	}
	now := time.Now().UTC()
	open := reach.Up()

	out := []Sample{ProbeResult(SignalTCPOpen, open, now, reach)}
	if open {
		out = append(out, Sample{
			Name:  SignalTCPConnectTime,
			Value: connectMS,
			TS:    now,
		})
	}
	return out, nil
}

// PingResult is one icmp probe run's outcome: how many echoes returned, the
// average round-trip time over them, and the classified reachability reason. A
// zero Received with a down Reason is a valid answer (the target did not echo),
// not an absence of data.
type PingResult struct {
	Received int
	AvgRTT   time.Duration
	Reason   Reachability
}

// Pinger is the ICMP probe boundary, faked in unit tests so collection logic is
// hermetic (no raw sockets, no privilege). A target that does not echo is DATA:
// Received==0 with a down Reason (Timedout / Prohibited / Unreachable). err is
// reserved for the one inconclusive case, an outpost that cannot do ICMP at all (or
// an unresolvable host), which the caller treats as no sample, never as down.
type Pinger interface {
	Ping(ctx context.Context, target string, count int, timeout time.Duration) (PingResult, error)
}

// CollectICMP runs one icmp (ping) task and returns its samples. A ping probe
// always emits icmp-reachable (up if any echo returned, else down, a property) carrying
// the verdict reason as a label, and emits icmp-rtt-avg (ms) ONLY when reachable
// (absent when unreachable). A target that does not answer is data, not an error;
// err is returned only when the outpost cannot attempt the probe at all (no ICMP
// capability, or an unresolvable host), so the caller skips the task rather than
// recording a false down.
func (r *Runner) CollectICMP(ctx context.Context, t ICMPTask) ([]Sample, error) {
	if t.Target == "" {
		return nil, fmt.Errorf("collection: icmp task: empty target")
	}
	count := t.Count
	if count <= 0 {
		count = defaultICMPCount
	}
	timeout := t.Timeout
	if timeout <= 0 {
		timeout = defaultICMPTimeout
	}
	res, err := r.Ping.Ping(ctx, t.Target, count, timeout)
	if err != nil {
		return nil, fmt.Errorf("collection: icmp ping %s: %w", t.Target, err)
	}
	now := time.Now().UTC()
	reachable := res.Received > 0

	out := []Sample{ProbeResult(SignalICMPReachable, reachable, now, pingReason(res))}
	if reachable {
		out = append(out, Sample{
			Name:  SignalICMPRTTAvg,
			Value: float64(res.AvgRTT) / float64(time.Millisecond),
			TS:    now,
		})
	}
	return out, nil
}

// The layer-7 ladder signals (#812): the response metrics born five-lane in
// the seed catalogs, and the responds/auth verdict properties beside
// endpoint-reachable. EventCollectionFailed is the occurrence a task lands
// when its payload or config cannot be used, never a silent drop; declared in
// probekeys, so it is ruled outpost-only with the rest (#1086).
const (
	SignalHTTPResponseTime         = probekeys.HTTPResponseTime
	SignalSSHHandshakeTime         = probekeys.SSHHandshakeTime
	SignalTelnetResponseTime       = probekeys.TelnetResponseTime
	SignalEndpointResponsive       = probekeys.EndpointResponsive
	SignalEndpointResponsiveReason = probekeys.EndpointResponsiveReason
	SignalEndpointAuthenticated    = probekeys.EndpointAuthenticated
	EventCollectionFailed          = probekeys.CollectionFailed
)

// HTTPTask is the parsed http reachability-plus-responsiveness unit an outpost
// runs: the request target (host:port), the per-attempt timeout, and for
// https the trust its handshake runs under (#902); nil TLS is plain http.
type HTTPTask struct {
	Target  string
	Timeout time.Duration
	TLS     *TLSTrust
	// Tally is the transport the probe counts under (#1647): http by
	// default, websocket for a websocket endpoint's probe, so the outpost's
	// row pairs with the listener the sim counts it on.
	Tally TallyTransport
}

// TelnetTask is the parsed telnet reachability unit (#1033): the dial
// target and the per-attempt timeout.
type TelnetTask struct {
	Target  string
	Timeout time.Duration
}

// CollectTelnet runs one telnet task: the L4 dial facts, and the responds
// rung (the component sent its first bytes, a negotiation or a banner:
// telnet-response-time when it did) as endpoint-responsive. A port that
// accepts and stays silent is reached but not responsive. The login is the
// held session's auth step, never the probe's: a probe that logged in every
// tick would retry a bad credential forever.
func (r *Runner) CollectTelnet(ctx context.Context, t TelnetTask) ([]Sample, error) {
	if t.Target == "" {
		return nil, fmt.Errorf("collection: telnet task: empty target")
	}
	res, err := r.Telnet.Probe(ctx, t.Target, t.Timeout)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	out := []Sample{ProbeResult(SignalTCPOpen, res.Dialed, now, res.Reason)}
	if res.Dialed {
		out = append(out, Sample{Name: SignalTCPConnectTime, Value: res.DialMS, TS: now})
	}
	responsive := "down"
	if res.Responded {
		responsive = "up"
		out = append(out, Sample{Name: SignalTelnetResponseTime, Value: res.ResponseMS, TS: now})
	}
	out = append(out, ladderReachability(SignalEndpointResponsive, responsive, res.Reason, now))
	return out, nil
}

// SSHTask is the parsed ssh unit: the dial target, the optional credential the
// auth rung tries (params today; secret references with #813), and the
// per-attempt timeout.
type SSHTask struct {
	Target   string
	Username string
	Password string
	Timeout  time.Duration
	// HostKeyPin is the endpoint's pinned host key (#1060).
	HostKeyPin string
}

// ladderReachability renders one responds/auth verdict as a property-lane text
// sample: the value is up/down (or yes/no for the auth rung), the reason label
// says why when down. The ingest consumer stores transitions only, so a probe
// may emit its verdict every run.
func ladderReachability(name, value string, reason Reachability, ts time.Time) Sample {
	return Sample{
		Name:   name,
		Text:   value,
		IsText: true,
		TS:     ts,
		Labels: map[string]string{ReasonLabel: string(reason)},
	}
}

// CollectHTTP runs one http task: the L4 dial facts (tcp-open, and
// tcp-connect-time when open) fall out of the same request, the L7 rung is
// whether a real HTTP response was drawn (http-response-time when it was, any
// status: a 500 is an API answering), and the endpoint-responsive verdict
// rides the property lane. A port that accepts but never answers is
// reached-but-not-responsive, distinct from port-closed. err is returned only
// when the target could not be attempted at all (inconclusive).
func (r *Runner) CollectHTTP(ctx context.Context, t HTTPTask) ([]Sample, error) {
	out, _, err := r.CollectHTTPResult(ctx, t)
	return out, err
}

// CollectHTTPResult is CollectHTTP with the probe's observation, which an
// https probe's gate reads (a certificate the trust refused). Over https the
// transport rung is the handshake (#902): the component answering it reads
// responsive, its timing lands as tls-handshake-time, a certificate the mode
// accepted lands its expiry and days left, and a response drawn after it
// lands http-response-time; a refused certificate lands no certificate fact.
func (r *Runner) CollectHTTPResult(ctx context.Context, t HTTPTask) ([]Sample, HTTPResult, error) {
	if t.Target == "" {
		return nil, HTTPResult{}, fmt.Errorf("collection: http task: empty target")
	}
	res, err := r.HTTP.Probe(ctx, t)
	if err != nil {
		return nil, HTTPResult{}, fmt.Errorf("collection: http probe %s: %w", t.Target, err)
	}
	now := time.Now().UTC()
	out := []Sample{ProbeResult(SignalTCPOpen, res.Dialed, now, res.Reason)}
	if res.Dialed {
		out = append(out, Sample{Name: SignalTCPConnectTime, Value: res.DialMS, TS: now})
	}
	responsive := "down"
	if res.Handshaken {
		out = append(out, Sample{Name: SignalTLSHandshakeTime, Value: res.HandshakeMS, TS: now})
	}
	if res.Responded || (t.TLS != nil && res.Handshaken) {
		responsive = "up"
	}
	if res.Responded {
		out = append(out, Sample{Name: SignalHTTPResponseTime, Value: res.ResponseMS, TS: now})
	}
	out = append(out, ladderReachability(SignalEndpointResponsive, responsive, res.Reason, now))
	if t.TLS != nil && res.Accepted && !res.Facts.NotAfter.IsZero() {
		out = append(out,
			Sample{Name: SignalTLSCertificateExpiry, Text: res.Facts.NotAfter.UTC().Format(time.RFC3339), IsText: true, TS: now},
			Sample{Name: SignalTLSCertificateDaysLeft, Value: DaysLeft(res.Facts.NotAfter, now), TS: now},
		)
	}
	return out, res, nil
}

// CollectSSH runs one ssh task: the L4 dial facts, the L7 rung (the key
// exchange reached authentication: ssh-handshake-time when it did), the
// endpoint-responsive verdict, and, ONLY when a credential was supplied, the
// endpoint-authenticated verdict (yes/no). A daemon that accepts the port but
// never completes the exchange is reached-but-not-responsive; one that
// completes it and refuses the credential is responded-but-not-authenticated.
func (r *Runner) CollectSSH(ctx context.Context, t SSHTask) ([]Sample, error) {
	out, _, err := r.CollectSSHResult(ctx, t)
	return out, err
}

// CollectSSHResult is CollectSSH with the probe's own result, which the
// outpost's gate reads (#1060): a refused credential, a changed host key.
func (r *Runner) CollectSSHResult(ctx context.Context, t SSHTask) ([]Sample, SSHResult, error) {
	if t.Target == "" {
		return nil, SSHResult{}, fmt.Errorf("collection: ssh task: empty target")
	}
	res, err := r.SSH.Probe(ctx, t.Target, SSHCredential{Username: t.Username, Password: t.Password, HostKeyPin: t.HostKeyPin}, t.Timeout)
	if err != nil {
		return nil, SSHResult{}, fmt.Errorf("collection: ssh probe %s: %w", t.Target, err)
	}
	now := time.Now().UTC()
	out := []Sample{ProbeResult(SignalTCPOpen, res.Dialed, now, res.Reason)}
	if res.Dialed {
		out = append(out, Sample{Name: SignalTCPConnectTime, Value: res.DialMS, TS: now})
	}
	responsive := "down"
	if res.Responded {
		responsive = "up"
		out = append(out, Sample{Name: SignalSSHHandshakeTime, Value: res.HandshakeMS, TS: now})
	}
	out = append(out, ladderReachability(SignalEndpointResponsive, responsive, res.Reason, now))
	if res.AuthAttempted {
		authed := "no"
		if res.Authenticated {
			authed = "yes"
		}
		out = append(out, ladderReachability(SignalEndpointAuthenticated, authed, res.Reason, now))
	}
	return out, res, nil
}
