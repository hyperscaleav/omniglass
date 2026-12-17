// Package probekeys declares the keys an outpost's own collection writes: the
// samples the native probes write (tcp, icmp, http, ssh, tls, udp, snmp, the
// endpoint verdicts they roll up into, and a held session's state), the event
// a task lands when it cannot collect, and who may write each.
// A leaf, so the probes (internal/collection), the writer-class ruling
// (internal/writerclass, the outpost-probe class the Storage Gateway enforces on
// every write and the driver spec's emit check reads, ADR-0161) and the push
// lane read this one declaration. A driver's keys are declared in its spec
// instead.
package probekeys

import (
	"maps"
	"slices"
	"strings"
)

// The probe metrics and verdict properties. Each is a seeded metric_type or
// property_type (internal/seed); the ingest drops a name the catalogs lack.
const (
	TCPOpen               = "tcp-open"
	TCPConnectTime        = "tcp-connect-time"
	ICMPReachable         = "icmp-reachable"
	ICMPRTTAvg            = "icmp-rtt-avg"
	HTTPResponseTime      = "http-response-time"
	SSHHandshakeTime      = "ssh-handshake-time"
	TelnetResponseTime    = "telnet-response-time"
	EndpointReachable     = "endpoint-reachable"
	EndpointResponsive    = "endpoint-responsive"
	EndpointAuthenticated = "endpoint-authenticated"
	// EndpointResponsiveReason is why a datagram endpoint's transport rung reads
	// as it does (#2567): the reason the rung's probe classified (responded,
	// timeout, refused). The verdict carries up or down alone, so this is how
	// the console tells a port that answered ICMP port-unreachable (refused,
	// "port closed") from silence (timeout, "no answer"). Written beside
	// endpoint-responsive by the udp and snmp request rungs, on change.
	EndpointResponsiveReason = "endpoint-responsive-reason"
	// SessionState is a held session's state per endpoint (#816), written
	// by the outpost's session machine on each transition.
	SessionState = "session-state"
	// SessionReason is why a held session is in its state (#1049), the
	// reason of its latest transition: `<class>: <device text>` when
	// rejected, so an event rule can alarm on it.
	SessionReason = "session-reason"
	// SSHHostKey is the host key an ssh session trusted (#1032): the key
	// trusted on first use and every matching key after, so the series is
	// the pin's history and a change shows as a rejection beside it.
	SSHHostKey = "ssh-host-key"
	// TLSHandshakeTime is the tls probe's handshake timing (#1035), one
	// observation per answered probe.
	TLSHandshakeTime = "tls-handshake-time"
	// TLSCertificate is the public key a tls endpoint pins (#1035): the key
	// a pin-mode connection trusted on first use (published again while the
	// worklist does not deliver it back), or the operator's declared key.
	TLSCertificate = "tls-certificate"
	// TLSCertificateExpiry is the not-after of the certificate a tls probe
	// accepted (RFC 3339), transition-only.
	TLSCertificateExpiry = "tls-certificate-expiry"
	// TLSCertificateDaysLeft is the days from the probe to that not-after,
	// one observation per probe, the number a threshold rule reads.
	TLSCertificateDaysLeft = "tls-certificate-days-left"
	// UDPResponseTime is the udp request rung's timing (#1037): from the
	// first send to the answer (a retry's wait included), one observation
	// per answered probe; a lost request lands none.
	UDPResponseTime = "udp-response-time"
	// SNMPResponseTime is the snmp request rung's timing (#821): from the
	// get to its answer, one observation per answered probe (an
	// authorizationError included); an unanswered get lands none.
	SNMPResponseTime = "snmp-response-time"
	// EndpointRejection is an endpoint's gate (#1056 ruling, ADR-0158): the
	// ladder rung a terminal refusal holds, its class, and the connection
	// fingerprint it holds for ("authenticated auth <fingerprint>"), or
	// "none"; a refusal of a changed key appends the pinned and the offered
	// key (#1078, ADR-0159; internal/collection/rejection reads the shape).
	// The worklist carries it back, so a restarted outpost honours it.
	EndpointRejection = "endpoint-rejection"
	// EndpointRejectionReason is why a gate holds (#1110): the refusal's
	// class and the component's own text (`auth: <device text>`), published
	// beside endpoint-rejection whenever the outpost records a gate, so an
	// endpoint with no held session (a probe's gate) still says why it was
	// refused. A gate adopted from the worklist publishes none.
	EndpointRejectionReason = "endpoint-rejection-reason"
	// CollectionFailed is the event an outpost lands when a task cannot collect
	// (#1086): an unusable config, a payload that did not parse, a driver
	// emit that did not extract. Its message is the outpost's account of its
	// own task, so it is outpost-only like every key above.
	CollectionFailed = "collection-failed"
	// PollDuration is the mean time of an endpoint's driver poll runs over
	// a report window (#1369), in milliseconds: every run of the endpoint's
	// polls, scheduled or run now, answered or failed, from its request to
	// its last emit. A window with no run lands none.
	PollDuration = "poll-duration"
	// PollCPUTime is the mean CPU the kernel charged an endpoint's driver
	// poll runs over a report window (#1870), in milliseconds: each run's
	// thread CPU clock, user plus system, read across the run on a thread
	// locked to it, so time blocked on the device is not in it. Work a run
	// hands to another goroutine (a held session's reader, the HTTP client's
	// connection goroutines) and the collector's background workers are not
	// either. A window with no run, or on a platform with no thread clock,
	// lands none.
	PollCPUTime = "poll-cpu-time"
	// PollFailureCount is how many of an endpoint's polls failed in a report
	// window (#1369): a run that faulted and landed nothing, or a due poll
	// the endpoint's gate refused, as the scheduler books a failure. Landed
	// only when nonzero. A poll held because the endpoint's probe reads it
	// unreachable is not one: it is counted apart, in PollHeldCount.
	PollFailureCount = "poll-failure-count"
	// PollHeldCount is how many of an endpoint's due polls its gate held in
	// a report window (#1650) because the endpoint's own probe reads it
	// unreachable, a disruptive command it was sent holds it (#1651), or a
	// connection upstream holds it (#1652, which holds its due probes too, counted
	// here): never sent, so not a failure and no backoff, counted once in
	// each interval it waits through. A poll whose held session is still
	// making its first connection counts here too (#2755). Landed only when
	// nonzero.
	PollHeldCount = "poll-held-count"
	// HoldExpiryCount is how many disruptions (#1651) of an endpoint the
	// hold backstop released in a report window: a disruptive command (a
	// reboot) closed its gate, and no up verdict came between the quiet
	// period's end and hold_seconds. Landed only when nonzero; any is a
	// device that did not come back in time, or a hold set too short.
	HoldExpiryCount = "hold-expiry-count"
	// PollDueCount is how many of an endpoint's polls fell due in a report
	// window (#1634), each on its own interval: held, refused and skipped
	// dues included. Landed only when nonzero. It is the denominator of the
	// endpoint's schedule loss.
	PollDueCount = "poll-due-count"
	// PollSkippedCount is how many of those dues the outpost skipped because
	// the poll's last run was still in flight (#1634): counted, never
	// queued behind it. Landed only when nonzero; skipped over due is the
	// endpoint's schedule loss.
	PollSkippedCount = "poll-skipped-count"
	// PushMessageCount is how many messages an endpoint's held session or
	// udp socket delivered that a listener claimed, over a report window
	// (#1369). Landed every window while the endpoint is held, zero
	// included, so a quiet device shows as quiet rather than as missing.
	PushMessageCount = "push-message-count"
	// PushUnclaimedCount is how many delivered messages no listener claimed
	// in a report window (#1369), the count the outpost's self-log already
	// tells per tick. Landed only when nonzero.
	PushUnclaimedCount = "push-unclaimed-count"
)

// Every constant above is ruled exactly once, in outpostOnly or in pushable
// (TestEveryKeyRuled reads them from this file and fails on a key in neither),
// so a new key cannot ship pushable by omission.

// outpostOnly are the native keys whose value only an outpost's own probe can know
// (#1080): the reachability verdicts and their rungs, the probe metrics and
// their timings, the outpost's account of its own collection (its polls' times
// and failures and its listeners' message counts, #1369), and the outpost's
// account of its own connection (a held
// session's state and reason, the host key it trusted, the gate it
// publishes and why, a tls endpoint's pin and certificate facts). The console reads
// each as the outpost's observation, and the gate and the pins (the ssh host key,
// the tls certificate's public key) steer what the outpost attempts (ADR-0158,
// ADR-0160), so the push lane refuses every one by name: a push may not forge
// a verdict or a timing, plant or lift a gate, or read a rejected session up.
var outpostOnly = []string{
	TCPOpen, TCPConnectTime, ICMPReachable, ICMPRTTAvg, HTTPResponseTime, SSHHandshakeTime, TelnetResponseTime,
	EndpointReachable, EndpointResponsive, EndpointResponsiveReason, EndpointAuthenticated, SessionState, SessionReason, SSHHostKey, EndpointRejection, EndpointRejectionReason,
	TLSHandshakeTime, TLSCertificate, TLSCertificateExpiry, TLSCertificateDaysLeft, UDPResponseTime, SNMPResponseTime,
	CollectionFailed, PollDuration, PollCPUTime, PollFailureCount, PollHeldCount, PollDueCount, PollSkippedCount, PushMessageCount, PushUnclaimedCount,
	HoldExpiryCount,
}

// pushable are the native keys a push may write too, each mapped to the
// one-line reason it may. None today: every native value is one only the
// probing outpost observes. A key moves here from outpostOnly only with its reason,
// and TestTelemetryPushRefusesNativeKeys then proves the push lane accepts it.
var pushable = map[string]string{}

// native is every key a native probe writes, whoever else may write it.
var native = slices.Concat(outpostOnly, slices.Collect(maps.Keys(pushable)))

// IsOutpostOnly reports a native key only an outpost's own collection may write,
// which the push lane refuses. It matches case-insensitively and ignores
// surrounding space, failing closed: a variant the catalog would refuse as
// unregistered today is refused as outpost-only should that lookup ever loosen.
func IsOutpostOnly(key string) bool {
	key = strings.TrimSpace(key)
	return slices.ContainsFunc(outpostOnly, func(k string) bool { return strings.EqualFold(k, key) })
}

// OutpostOnly is every outpost-only key, sorted, a fresh slice each call: the
// outpost-probe writer class (internal/writerclass).
func OutpostOnly() []string {
	out := slices.Clone(outpostOnly)
	slices.Sort(out)
	return out
}

// Native is every key a native probe writes, sorted, a fresh slice each call.
func Native() []string {
	out := slices.Clone(native)
	slices.Sort(out)
	return out
}

// IsNative reports whether a native probe writes key.
func IsNative(key string) bool { return slices.Contains(native, key) }
