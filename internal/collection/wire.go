package collection

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// The outpost-server control-plane wire, checkpoint 2: JSON over NATS. The
// telemetry Event (protobuf over JetStream) is checkpoint 3. Subjects encode the
// outpost name in their last token, and each outpost's NATS credential is permitted
// only its own subjects, so the subject IS the per-outpost isolation boundary.
const (
	// subjectPrefix namespaces every control-plane subject.
	subjectPrefix = "og.v1."
	// WorklistWildcard / HeartbeatWildcard are the server-side subscriptions
	// (single-token outpost wildcard), so an outpost name is always one subject token.
	WorklistWildcard  = subjectPrefix + "worklist.*"
	HeartbeatWildcard = subjectPrefix + "heartbeat.*"
	// CommandWildcard / CommandStatusWildcard are the server-side subscriptions
	// for the command queue pull and the execution reports (#815).
	CommandWildcard       = subjectPrefix + "command.*"
	CommandStatusWildcard = subjectPrefix + "commandstatus.*"
	// TelemetryWildcard is the server-side JetStream stream subject: every outpost's
	// telemetry publish (single-token outpost wildcard), mirroring WorklistWildcard.
	TelemetryWildcard = subjectPrefix + "telemetry.*"
	// EnrollWildcard / RenewWildcard are the server-side subscriptions for an
	// outpost's certificate (#1250): its first, and each renewal.
	EnrollWildcard = subjectPrefix + "enroll.*"
	RenewWildcard  = subjectPrefix + "renew.*"
	// APITelemetrySubject is the trusted push lane: the API publishes a batch here
	// after it has authorized the caller against the declared owner, so the consumer
	// believes that owner. Only the server's own credential can publish here (an outpost
	// grant is an explicit allow-list of its own subjects).
	//
	// It is deliberately NOT a token under TelemetryWildcard. That wildcard is
	// single-token and an outpost's grant covers og.v1.telemetry.<its-own-name>, so a
	// outpost named "api" (or whatever literal we reserved there) would be handed the
	// trusted subject and could publish a forged, pre-authorized owner. Putting the
	// lane in its own segment makes that structurally impossible rather than
	// dependent on nobody choosing an awkward outpost name.
	APITelemetrySubject = subjectPrefix + "api.telemetry"
)

// WorklistSubject is where an outpost requests its worklist (request-reply).
func WorklistSubject(outpost string) string { return subjectPrefix + "worklist." + outpost }

// HeartbeatSubject is where an outpost publishes its liveness heartbeat.
func HeartbeatSubject(outpost string) string { return subjectPrefix + "heartbeat." + outpost }

// TelemetrySubject is an outpost's telemetry publish subject, bound into the
// OG_TELEMETRY JetStream stream.
func TelemetrySubject(outpost string) string { return subjectPrefix + "telemetry." + outpost }

// WorklistChangedSubject is where the server nudges an outpost to re-pull its
// worklist the moment a committed write changes it (#1945). The message is
// empty: the nudge says only "pull now", and the outpost coalesces a burst.
func WorklistChangedSubject(outpost string) string {
	return subjectPrefix + "worklist-changed." + outpost
}

// CommandSubject is where an outpost pulls its pending command queue (#815), a
// request-reply mirroring the worklist: the reply is the commands resolved and
// rendered for this outpost, marked dispatched by the pull itself.
func CommandSubject(outpost string) string { return subjectPrefix + "command." + outpost }

// CommandStatusSubject is where an outpost reports a command's execution outcome.
func CommandStatusSubject(outpost string) string { return subjectPrefix + "commandstatus." + outpost }

// EnrollSubject is where an outpost asks for its first certificate. A
// connection signed in with an enrollment token may use this subject and no
// other.
func EnrollSubject(outpost string) string { return subjectPrefix + "enroll." + outpost }

// RenewSubject is where an outpost signed in with its certificate asks for one
// that lasts longer.
func RenewSubject(outpost string) string { return subjectPrefix + "renew." + outpost }

// EnrollInboxPrefix is where the answer to an enrollment arrives. It is not
// the outpost's own inbox: a token that was already used can still ask, and
// must not hear the replies meant for the outpost (its worklist has secrets).
func EnrollInboxPrefix(outpost string) string { return "_ENROLL." + outpost }

// CertificateRequest asks for an outpost's certificate.
type CertificateRequest struct {
	// Request is the PKCS #10 certificate request, in DER.
	Request []byte `json:"request"`
	// Secret is the enrollment token's secret, sent inside TLS alone. Its hash
	// would not do: the claim sends that, maybe over plain HTTP. A renewal has
	// none.
	Secret string `json:"secret,omitempty"`
}

// CertificateReply answers a CertificateRequest with one of its fields.
type CertificateReply struct {
	// Certificate is the signed certificate, in PEM.
	Certificate string `json:"certificate,omitempty"`
	// Refused is why the server will never sign this request.
	Refused string `json:"refused,omitempty"`
	// Failed is why it could not this time; asking again may work.
	Failed string `json:"failed,omitempty"`
}

// InboxPrefix is an outpost's private request-reply inbox namespace, so an outpost's
// subscribe grant covers only its own reply inboxes, never another outpost's.
func InboxPrefix(outpost string) string { return "_INBOX." + outpost }

// OutpostFromSubject extracts the outpost name (the last subject token) from a
// control-plane subject, e.g. og.v1.heartbeat.outpost-a -> outpost-a.
func OutpostFromSubject(subject string) string {
	if i := strings.LastIndex(subject, "."); i >= 0 {
		return subject[i+1:]
	}
	return subject
}

// TaskSpec is one enabled task in a worklist reply: the content-addressed task
// plus the placement-bound endpoint it runs over. EndpointID is the
// outpost-unique endpoint key (names are unique only per component), which a
// held session is keyed by (#816). EndpointParams and Spec are
// raw jsonb passed through from storage. Secrets carries a driver task's
// unsealed secret inputs (#814), resolved server-side at reply time; the
// per-outpost subject grant is the isolation boundary, so an outpost only ever
// receives the credentials of endpoints placed on it.
type TaskSpec struct {
	ID             string                       `json:"id"`
	Mode           string                       `json:"mode"`
	EndpointID     string                       `json:"endpoint_id,omitempty"`
	EndpointName   string                       `json:"endpoint_name"`
	Transport      string                       `json:"transport"`
	EndpointParams json.RawMessage              `json:"endpoint_params,omitempty"`
	Spec           json.RawMessage              `json:"spec,omitempty"`
	Secrets        map[string]map[string]string `json:"secrets,omitempty"`
	// Mask is the plaintext of each field of Secrets its secret type marks
	// secret: what the outpost masks out of everything the task collects
	// before it publishes, so a component echoing its credential back never
	// puts it on the stream.
	Mask []string `json:"mask,omitempty"`
	// Session is the endpoint's driver's session block (#1049): its auth
	// step, terminal replies and re-probe, read off the live driver spec.
	Session *driver.SessionSpec `json:"session,omitempty"`
	// SessionRetry counts the operator's :retry calls on the endpoint; a
	// rejected session redials once when it moves, and nothing else moves it.
	SessionRetry int64 `json:"session_retry,omitempty"`
	// HostKey is the ssh host key the endpoint's session pins (#1032): the
	// operator's declared key, else the key the outpost trusted on first use;
	// empty before first use.
	HostKey string `json:"host_key,omitempty"`
	// CertificatePin is the tls public key the endpoint pins (#1035): the
	// operator's declared key, else the key the outpost trusted on first use,
	// empty before first use. Delivered in every mode; only pin mode judges
	// a handshake by it.
	CertificatePin string `json:"certificate_pin,omitempty"`
	// Fingerprint is the connection fingerprint (#1056 ruling, ADR-0158):
	// a digest over every input a connection to the endpoint is made with.
	// A gate holds while it is unchanged. Never logged.
	Fingerprint string `json:"fingerprint,omitempty"`
	// Rejection is the endpoint's last published endpoint-rejection, so a
	// restarted outpost honors a gate it did not see happen.
	Rejection string `json:"rejection,omitempty"`
	// Ladder is the endpoint's resolved reachability ladder (ADR-0158);
	// nil for a bare endpoint.
	Ladder *driver.EffectiveLadder `json:"ladder,omitempty"`
	// ComponentID is the component the endpoint hangs off (#1652), which a
	// network link names; carried only beside PathUpstreams, since an
	// upstream's component rides the edge that names it.
	ComponentID string `json:"component_id,omitempty"`
	// PathUpstreams is every component the endpoint's component is reached
	// through (a network link, #1652), with the upstream's in-band
	// endpoints placed on this outpost. None for an out-of-band endpoint,
	// which is never held by a path upstream.
	PathUpstreams []PathUpstream `json:"path_upstreams,omitempty"`
}

// PathUpstream is one path upstream of a task's component (#1652): the
// upstream component, its name, and its in-band endpoints on the task's outpost,
// whose gates hold the task's endpoint.
type PathUpstream struct {
	ComponentID   string   `json:"component_id"`
	ComponentName string   `json:"component_name"`
	EndpointIDs   []string `json:"endpoint_ids"`
}

// WorklistReply is the server's response to a worklist request: the outpost's
// enabled tasks plus the config generation (advances at operator-config pace).
// Its JSON is the grouped wire (worklist_group.go, #1583): tasks under their
// endpoint, which carries its fields once, so these fields take no tags.
type WorklistReply struct {
	Tasks            []TaskSpec
	ConfigGeneration int64
	// ReportSeconds is the platform's collection report window (#1369,
	// collection.report_seconds): how long each endpoint's collection
	// telemetry covers. Zero leaves the outpost's own.
	ReportSeconds int
}

// ReportEvery is the worklist's collection report window; zero when it
// carries none.
func (w WorklistReply) ReportEvery() time.Duration {
	return time.Duration(w.ReportSeconds) * time.Second
}

// Heartbeat is an outpost's liveness publish payload.
type Heartbeat struct {
	Outpost string    `json:"outpost"`
	At      time.Time `json:"at"`
	// Version is the release the outpost runs (#3403). An outpost from before
	// it sends none.
	Version string `json:"version,omitempty"`
}

// CommandDelivery is one command rendered for an outpost's queue (#815): what to
// send (the rendered line), over which transport, to which target.
type CommandDelivery struct {
	// Redelivery says an outpost has been handed this command before. An
	// outpost that runs it and does not remember the first time cannot know
	// what that did, so a failure is Unanswered (#4253).
	Redelivery  bool   `json:"redelivery,omitempty"`
	ID          int64  `json:"id"`
	CommandType string `json:"command_type"`
	Transport   string `json:"transport"`
	Target      string `json:"target"`
	Line        string `json:"line,omitempty"`
	// EndpointID is the endpoint the command dispatched to, so an outpost that
	// holds a session there actuates over it (#817); Reply is the binding's
	// declared reply shape, which picks the answer out of that session's
	// pushes.
	EndpointID string        `json:"endpoint_id,omitempty"`
	Reply      *driver.Reply `json:"reply,omitempty"`
	// SessionOnly says the command rides the endpoint's held session or
	// fails (#1049): its driver declares a session, or its transport has no
	// stateless line. A throwaway connection would skip the auth step, or
	// retry a credential the session was rejected for.
	SessionOnly bool `json:"session_only,omitempty"`
	// Retries is how many times a udp command is re-sent when no answer
	// comes (#1037): its binding's declaration, else none.
	Retries int `json:"retries,omitempty"`
	// Request is an http command's rendered request (#902): its method,
	// path, query, headers, body and the format its answer is read in. It
	// never carries a credential: the outpost applies the endpoint's declared
	// scheme from what its worklist delivered.
	Request *driver.Request `json:"request,omitempty"`
	// Disruptive says the command takes its device down (#1651): before it
	// sends, the outpost closes the gate of every endpoint in HoldEndpoints
	// (each endpoint of the component placed on this outpost), runs nothing
	// against them for QuietSeconds, then reopens each on its own first up
	// verdict, with HoldSeconds the counted backstop. HoldReason is what
	// happens to what is held, power or reboot (#4165). It is told and changes
	// nothing the outpost does, so an outpost that does not know it, or a
	// server that does not send it, holds the same.
	Disruptive    bool     `json:"disruptive,omitempty"`
	QuietSeconds  int      `json:"quiet_seconds,omitempty"`
	HoldSeconds   int      `json:"hold_seconds,omitempty"`
	HoldReason    string   `json:"hold_reason,omitempty"`
	HoldEndpoints []string `json:"hold_endpoints,omitempty"`
	// Watch is the command's settle watch (#2891): each task the outpost
	// reads every EveryMs for ForMs from receiving it, beside its own
	// cadence, while the command is unsettled. The outpost learns nothing of
	// settlement, so it reads to the end of the window.
	Watch []SettleWatch `json:"watch,omitempty"`
	// SettleMs is how long a reading may still confirm the command, a duration
	// as SettleWatch.ForMs is. The outpost lists the command with every reading
	// it starts after running it, that long (#4335). Zero for a command nothing
	// observed settles, and from a server that reads no lists.
	SettleMs int64 `json:"settle_ms,omitempty"`
}

// CommandRun is a command the outpost ran that a reading may still confirm.
type CommandRun struct {
	ID       int64 `json:"id"`
	SettleMs int64 `json:"settle_ms"`
}

// CommandPull is an outpost's request for its command queue. An empty body,
// which an older outpost sends, asks for the commands alone.
type CommandPull struct {
	// Started asks for the commands this outpost ran before it started: it
	// keeps them in memory, so a restart loses them (#4335).
	Started bool `json:"started,omitempty"`
}

// SettleWatch is one task a delivered command's settle watch reads. ForMs is
// the window that is left when the server answers the pull, a duration and
// not a timestamp (#2912): the outpost counts it on its own clock, so a clock
// that disagrees with the server's neither cuts the watch short nor stretches
// it.
type SettleWatch struct {
	TaskID  string `json:"task_id"`
	EveryMs int64  `json:"every_ms"`
	ForMs   int64  `json:"for_ms"`
}

// CommandPullReply is the server's response to a command queue pull.
type CommandPullReply struct {
	Commands []CommandDelivery `json:"commands"`
	// Refused is why the server sent no commands (#3403).
	Refused string `json:"refused,omitempty"`
	// Ran answers CommandPull.Started.
	Ran []CommandRun `json:"ran,omitempty"`
	// RanUnread says the server could not read Ran, so the outpost asks again
	// on its next pull (#4335).
	RanUnread bool `json:"ran_unread,omitempty"`
}

// CommandStatus is an outpost's execution report for one command: an empty Error
// is a successful actuation. Settlement stays the server's separate judgment
// of observed against intended.
type CommandStatus struct {
	ID    int64  `json:"id"`
	Error string `json:"error,omitempty"`
	// Reply is the device's answer to the command, which a binding that
	// settles from the response reads on the server (ADR-0141).
	Reply string `json:"reply,omitempty"`
	// Unanswered says nobody knows whether the command ran: it went out and
	// no answer says (AnswerLost), or this run repeats a delivery the
	// outpost does not remember. The server does not fail a settleable
	// command on such an Error (#4253). It is always sent; nil is an outpost
	// from before the field, which cannot say.
	Unanswered *bool `json:"unanswered"`
	// ListsRuns says this outpost sends, with each reading, the ids of the
	// commands it had run before the reading started (TaskGroup.commands_run,
	// #4335), so a reading of its own that leaves this one out never confirms
	// it. An outpost from before the field sends no ids and leaves it false.
	ListsRuns bool `json:"lists_runs,omitempty"`
}
