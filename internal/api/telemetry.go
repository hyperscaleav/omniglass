package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/key"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/internal/wholenumber"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The push-ingest write BFF: a first-party route that accepts telemetry in OUR
// schema (a webhook, by contrast, is the case where we do not control the payload
// and something has to normalize it, which is driver work). It is the second ingest
// lane beside the outpost's, and the two differ in exactly one respect: where the owner
// comes from. An outpost cannot be trusted to name its own owner, so the server derives
// it from the task's interface; a scoped user can be, because the scope check
// is the fence.
//
// The route authorizes, resolves and validates, then publishes onto the data lane
// (og.v1.api.telemetry) rather than writing to Postgres directly. That is deliberate:
// the rule engine is designed as a stream consumer, so anything skipping the stream
// would be invisible to every rule, alarm, and derivation. One lane for history,
// regardless of how a record arrived.

// pushBatchLimit bounds how many items one batch may carry, so a single request
// cannot pin the catalog snapshot or the publish path for an unbounded time.
//
// The encoded SIZE needs no guard of its own: Huma already caps the request body at
// 1 MiB (a larger body is a 413 before this handler runs), and protobuf encodes more
// compactly than the JSON it came from, so a batch that passed that cap cannot
// exceed NATS's 1 MiB default max payload.
const pushBatchLimit = 1000

// TelemetryPublisher publishes an authorized batch onto the API telemetry lane. The
// bus server implements it; the API holds only this seam, so the route is testable
// with a fake and the handler never owns a NATS connection.
type TelemetryPublisher interface {
	PublishTelemetry(ctx context.Context, b *ogv1.TelemetryBatch) error
}

type pushMetric struct {
	Namespace string    `json:"namespace,omitempty" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The catalog namespace the name is read in: builtin for the platform's type, local for the operator's, or another the operator named. Omit to walk the search path, the operator's type first, then the platform's. Set, the name is read in that namespace only, reaching a builtin type the operator's type of the same name shadows; a namespace holding no such type rejects the item"`
	Name      string    `json:"name" minLength:"1" doc:"A registered metric_type name"`
	Instance  string    `json:"instance,omitempty" doc:"Which value of the key on the owner this is (a port, an outlet, a channel); omit for the owner's own value. The observer is the batch's source, not the instance. An instance naming a transport is read as that endpoint's, so one naming no endpoint on the owner refuses the batch with a 422"`
	Value     float64   `json:"value" doc:"The numeric observation"`
	TS        time.Time `json:"ts,omitempty" doc:"When this was observed; defaults to the batch timestamp, then to ingest time"`
}

// sentValue is a value a component reports, with a large whole number kept as
// sent. A push is a machine's own post, so it is never refused for one (#4420):
// that would lose every other reading in the batch. Reading its own JSON is what
// takes it out of refuseLargeNumbers. Every other number is read as into an any.
type sentValue struct{ v any }

func (s *sentValue) UnmarshalJSON(b []byte) (err error) {
	s.v, err = wholenumber.DecodeWhole(b)
	return err
}

// Schema keeps the wire schema that of an any value.
func (sentValue) Schema(huma.Registry) *huma.Schema { return &huma.Schema{} }

type pushProperty struct {
	Namespace string    `json:"namespace,omitempty" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The catalog namespace the name is read in: builtin for the platform's type, local for the operator's, or another the operator named. Omit to walk the search path, the operator's type first, then the platform's. Set, the name is read in that namespace only, reaching a builtin type the operator's type of the same name shadows; a namespace holding no such type rejects the item"`
	Name      string    `json:"name" minLength:"1" doc:"A registered property_type name"`
	Instance  string    `json:"instance,omitempty" doc:"Which value of the key on the owner this is (a port, an outlet, a channel); omit for the owner's own value. The observer is the batch's source, not the instance. An instance naming a transport is read as that endpoint's, so one naming no endpoint on the owner refuses the batch with a 422"`
	Value     sentValue `json:"value" doc:"The observed value, shaped by the type's data_type and validated against its validation schema"`
	TS        time.Time `json:"ts,omitempty" doc:"When this was observed; defaults to the batch timestamp, then to ingest time"`
}

type pushEvent struct {
	Namespace string    `json:"namespace,omitempty" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The catalog namespace the name is read in: builtin for the platform's type, local for the operator's, or another the operator named. Omit to walk the search path, the operator's type first, then the platform's. Set, the name is read in that namespace only, reaching a builtin type the operator's type of the same name shadows; a namespace holding no such type rejects the item"`
	Name      string    `json:"name" minLength:"1" doc:"A registered event_type name"`
	Instance  string    `json:"instance,omitempty" doc:"Which value of the key on the owner this is (a port, an outlet, a channel); omit for the owner's own value. The observer is the batch's source, not the instance. An instance naming a transport is read as that endpoint's, so one naming no endpoint on the owner refuses the batch with a 422"`
	Message   string    `json:"message,omitempty" doc:"The occurrence's human-readable line"`
	Payload   sentValue `json:"payload,omitempty" doc:"The occurrence's structured payload, validated against the event_type's payload schema"`
	TS        time.Time `json:"ts,omitempty" doc:"When this occurred; defaults to the batch timestamp, then to ingest time"`
}

type pushLog struct {
	Message       string    `json:"message" minLength:"1" doc:"The raw log text"`
	Source        string    `json:"source,omitempty" doc:"The channel the line arrived on; falls back to the batch source"`
	Severity      string    `json:"severity,omitempty" doc:"The line's severity, when classified"`
	Facility      string    `json:"facility,omitempty" doc:"The line's facility, when classified"`
	CorrelationID string    `json:"correlation_id,omitempty" doc:"Threads related lines and their derived events"`
	TS            time.Time `json:"ts,omitempty" doc:"When the line arrived; defaults to the batch timestamp"`
}

type pushRecordKey struct {
	Key   string `json:"key" minLength:"1" maxLength:"256" doc:"The property type that names the record, such as a booking service's ID for the place it books"`
	Value string `json:"value" minLength:"1" maxLength:"256" doc:"The record's own ID at the service"`
}

type pushRecord struct {
	RecordKey  pushRecordKey  `json:"record_key" doc:"Which record this is. The service's manages relationship for this key and value says which system or component the values land on. The sender cannot choose one"`
	Metrics    []pushMetric   `json:"metrics,omitempty" doc:"Numeric observations the record carries"`
	Properties []pushProperty `json:"properties,omitempty" doc:"Categorical observations the record carries"`
	Events     []pushEvent    `json:"events,omitempty" doc:"Occurrences the record carries"`
	Logs       []pushLog      `json:"logs,omitempty" doc:"Log lines the record carries. A line lands once, on the component the record is about, and names the managing component it came through. A record about a system, or one no relationship matches, keeps its lines on the managing component"`
}

type pushInput struct {
	Body struct {
		Owner struct {
			Kind string `json:"kind" minLength:"1" doc:"What owns the batch: component, the only kind there is. A system is refused: send what a service knows about a system as one of the service's records"`
			Ref  string `json:"ref" minLength:"1" doc:"The owning component, by name or id"`
		} `json:"owner" doc:"The component that sent the batch. Its own values and log lines land on it, and its records on what it manages"`
		Source     string         `json:"source,omitempty" doc:"Who observed this batch, recorded as the source on every row: an endpoint of the owner by name (an endpoint is named by its transport), or the sender's own name (a cloud service). A source naming a transport the owner has no endpoint of refuses the batch with a 422, and so does one naming any endpoint when the batch carries records"`
		TS         time.Time      `json:"ts,omitempty" doc:"Batch timestamp; a per-item timestamp overrides it"`
		Metrics    []pushMetric   `json:"metrics,omitempty" doc:"Numeric observations, validated against metric_type"`
		Properties []pushProperty `json:"properties,omitempty" doc:"Categorical observations, validated against property_type and each type's validation schema"`
		Events     []pushEvent    `json:"events,omitempty" doc:"Natively caught occurrences, validated against event_type"`
		Logs       []pushLog      `json:"logs,omitempty" doc:"Raw untyped log lines. No catalog gate"`
		Records    []pushRecord   `json:"records,omitempty" doc:"What a service says about the systems and components it manages, one record each. Only a component whose product is a service may send them. A record that matches no relationship is kept with its history, about no system or component, and listed with the service's unmatched records"`
	}
}

type pushRejection struct {
	Namespace string         `json:"namespace,omitempty"`
	Name      string         `json:"name"`
	Reason    string         `json:"reason"`
	RecordKey *pushRecordKey `json:"record_key,omitempty" doc:"The record the value was in, as it was sent; absent for the component's own value"`
}

// recordName is a record as a refusal names it, from what its sender sent.
func recordName(key, value string) string { return fmt.Sprintf("record %s %q", key, value) }

// inNamespace is rej naming the namespace the item was read in.
func inNamespace(rej pushRejection, namespace string) pushRejection {
	rej.Namespace = namespace
	return rej
}

type pushOutput struct {
	Status int
	Body   struct {
		Accepted struct {
			Metrics    int `json:"metrics"`
			Properties int `json:"properties"`
			Events     int `json:"events"`
			Logs       int `json:"logs"`
			Records    int `json:"records" doc:"Records with at least one accepted value. The values are in the counts above. Accepted means taken in, not matched to a relationship"`
		} `json:"accepted"`
		Rejected []pushRejection `json:"rejected,omitempty" doc:"Names dropped by reject-not-project. Reported synchronously so a caller learns about a typo"`
	}
}

// registerTelemetryRoutes wires the push-ingest write surface.
func registerTelemetryRoutes(api huma.API, a *authenticator, gw storage.Gateway, pub TelemetryPublisher) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "push-telemetry",
		Method:        http.MethodPost,
		Path:          "/telemetry:push",
		DefaultStatus: http.StatusAccepted,
		Metadata:      map[string]any{keepZeroBytes: true},
		Summary:       "Push telemetry for a component",
		Description: "Accepts per-lane observations (metrics, properties, events) and raw log lines for one component and " +
			"publishes them onto the ingest lane. Each lane validates against its own catalog: an unregistered name is " +
			"rejected and reported in the response rather than silently dropped, and a property or event payload " +
			"violating its type's schema refuses the batch with a 422. Every key has one writer class, and a push " +
			"writes only a collected key: a built-in key an outpost writes (a reachability or rung, a probe metric " +
			"or timing, a held session's state, collection-failed, an endpoint's collection telemetry) is an outpost's own " +
			"observation and a platform key (health, the webhook receiver's counts) is the platform's, each rejected " +
			"by name on every lane; a key a calc rule outputs is rejected " +
			"naming the rule. The owner is the component that sends the batch. A system as the owner is refused with a " +
			"422: what a service knows about a system goes in its records. Each record names itself with a record_key, " +
			"and the service's manages relationship for that key and value says where its values land. A record no " +
			"relationship matches is kept, about no system or component, and listed with the service's unmatched records, and the sender never " +
			"chooses where a record goes. Only a component whose product is a service may send records. The batch's source is its observer: a source naming a transport claims " +
			"one of the owner's endpoints, so one naming no endpoint on the owner refuses the batch with a 422 naming it " +
			"and listing the owner's endpoints, while a sender's own name or no source lands. A batch that carries records may not name an endpoint as its source at all (a 422): a record is observed by the push, not by an endpoint. An " +
			"observation's instance names which value of the key it is (a port, an outlet), or none for the owner's own " +
			"value; one naming a transport is read as that endpoint's, so it too must name an endpoint of the owner. " +
			"Gated by telemetry:push, whose scope must " +
			"cover the component (one check per batch): the push scope alone is enough to see it (no component:read is " +
			"needed), a component outside both the push scope and the caller's component:read is a non-disclosing 404, and one the caller can read but may not push to is a 403.",
	}, "telemetry", "push"), func(ctx context.Context, in *pushInput) (*pushOutput, error) {
		if pub == nil {
			return nil, huma.Error503ServiceUnavailable("telemetry ingest is unavailable (no bus)")
		}
		switch in.Body.Owner.Kind {
		case "component":
		case "system":
			return nil, huma.Error422UnprocessableEntity("owner.kind system is refused: a push is owned by the component that sends it. " +
				"Push as the service that knows about the system, and put the values in records, each named by its record_key; " +
				"the service's manages relationship says which system each record is about")
		default:
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("owner.kind %q is refused: a push is owned by the component that sends it, so use component", in.Body.Owner.Kind))
		}
		items := len(in.Body.Metrics) + len(in.Body.Properties) + len(in.Body.Events) + len(in.Body.Logs)
		for i, r := range in.Body.Records {
			n := len(r.Metrics) + len(r.Properties) + len(r.Events) + len(r.Logs)
			if n == 0 {
				return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("record %d (%s %q) carries no value", i+1, r.RecordKey.Key, r.RecordKey.Value))
			}
			if err := driver.ValidIdentity(driver.Identity{Key: r.RecordKey.Key, Value: r.RecordKey.Value}); err != nil {
				return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("record %d: record_key: %v", i+1, err))
			}
			items += n
		}
		if items == 0 {
			return nil, huma.Error422UnprocessableEntity("a batch must carry at least one observation or log line")
		}
		if items > pushBatchLimit {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("a batch may carry at most %d values and log lines, its records' values included; this one has %d, so send it as several", pushBatchLimit, items))
		}

		// Scope is the fence that makes a caller-declared owner trustworthy
		// (ADR-0752, superseding the 2026-08-27 ruling on #752): the owner is
		// a component, resolved the way every route that acts on one is (#736,
		// ADR-0116). The ACTION scope is the one that
		// confers telemetry:push, never a read: a user routinely holds a
		// wide read and a narrow write (viewer over the fleet plus operator on
		// one component), so fencing with the read scope would let it push to
		// anything it can see. Push is the stronger grant, so its own scope is
		// also enough to see the owner: a push-only integration (no read)
		// pushes where it is granted and learns nothing else. The caller's
		// component read decides only which refusal a miss is owed:
		// an owner outside both scopes is the non-disclosing 404, and one it
		// can read but not push the truthful 403, safe because only a caller
		// who could read that row anyway can meet it.
		//
		// This is the ONLY fence on the write: the route publishes to the bus, and the
		// consumer that finally writes runs as a trusted server process with no scope of
		// its own. Nothing downstream will catch a mistake made here. It runs once per
		// batch (a batch has one owner), never per sample; the second resolve runs
		// only on a refusal, to choose its status.
		//
		// The fence covers the component alone. Its records (#3633) name no
		// owner, and nothing here reads where one would land: the consumer
		// places each through this one component's own live relationships,
		// which a person made with update on the far end. So a token can add
		// values to what its service already manages, and to nothing else.
		ownerID, err := resolvePushOwner(ctx, a, gw, in.Body.Owner.Ref)
		if err != nil {
			return nil, err
		}
		if len(in.Body.Records) > 0 {
			service, err := gw.ComponentIsService(ctx, ownerID)
			if err != nil {
				return nil, huma.Error500InternalServerError("read the owner's product")
			}
			if !service {
				return nil, huma.Error422UnprocessableEntity("only a service can send records, and this component's product is not one: " +
					"send the component's own values, or set its product to one whose kind is service")
			}
		}

		// Reject-not-project, applied HERE so rejection is synchronous. Publishing is
		// asynchronous, so a route that validated nothing would have to answer "202,
		// and good luck", which is useless to a human who mistyped a property name.
		// The catalog is an in-memory snapshot, so this costs a map lookup per name.
		metricTypes, err := gw.ListMetricTypes(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("read catalog")
		}
		properties, err := gw.ListPropertyTypes(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("read catalog")
		}
		eventTypes, err := gw.ListEventTypes(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("read catalog")
		}
		reg := collection.NewCatalog(metricTypes, properties, eventTypes)

		out := &pushOutput{Status: http.StatusAccepted}
		batch := &ogv1.TelemetryBatch{
			// The resolved id, not a name: this is the one and only authorization
			// fence on the write (see the comment above), and the consumer
			// that lands this batch runs untrusted-input-shaped re-resolves on
			// every lane (ownerArcValue -> scopedByName). Publishing the name
			// back out means an owner authorized cleanly by its stable uuid
			// gets silently re-resolved by a name that #627 no longer
			// guarantees is unique, discarding the batch after Term()
			// with no operator-visible error even though the caller already
			// got its 202. The wire's Owner.Ref stays dual-accept
			// (ADR-0062, proto/og/v1/telemetry.proto) for any other producer;
			// this route always has an id in hand, so it sends it.
			Owner:  &ogv1.Owner{Kind: "component", Ref: ownerID},
			Source: in.Body.Source,
		}
		if !in.Body.TS.IsZero() {
			batch.Ts = timestamppb.New(in.Body.TS.UTC())
		}

		// Reject-not-project is per lane: a name unknown to the lane's OWN catalog
		// is reported in the rejected list, even when another catalog knows it. A
		// value that fails its type's schema refuses the whole request with a 422
		// instead (the #594 contract): the caller declared the right name, so the
		// mistake is in the data, and half-landing a batch around it would leave
		// the caller guessing which rows exist.
		//
		// A reserved key is refused first, by name and on every lane (#1080,
		// ADR-0161): a native probe key is an outpost's own observation and a
		// platform key the platform's, so its reason names that, not a lane the
		// caller could switch to. A registered key is then held to its writer
		// class, which refuses a calc rule's output naming the rule. The
		// Storage Gateway holds the consumer's write to the same ruling; this
		// is where the caller hears it.
		take := pushItems{reg: reg, batch: batch, rejected: &out.Body.Rejected}
		if err := take.add(nil, in.Body.Metrics, in.Body.Properties, in.Body.Events); err != nil {
			return nil, err
		}
		// A record's values take the same checks as the component's own, each
		// carrying the record it came from. An unknown record key is refused
		// whole: every record under it would be lost.
		for _, r := range in.Body.Records {
			if _, ok := reg.PropertyIn("", r.RecordKey.Key); !ok {
				return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("record_key %q is not a registered property type", r.RecordKey.Key))
			}
			before := take.count()
			if err := take.add(&ogv1.Identity{Key: r.RecordKey.Key, Value: r.RecordKey.Value}, r.Metrics, r.Properties, r.Events); err != nil {
				return nil, err
			}
			recorded := take.count() > before
			for _, l := range r.Logs {
				batch.Logs = append(batch.Logs, pushLine(l, &ogv1.Identity{Key: r.RecordKey.Key, Value: r.RecordKey.Value}))
				recorded = true
			}
			if recorded {
				out.Body.Accepted.Records++
			}
		}

		for _, l := range in.Body.Logs {
			batch.Logs = append(batch.Logs, pushLine(l, nil))
		}

		// Everything rejected means nothing to publish: report it and stop rather than
		// putting an empty batch on the lane.
		accepted := len(batch.Metrics) + len(batch.Properties) + len(batch.Events) + len(batch.Logs)
		if accepted == 0 {
			return out, nil
		}
		// An observation's observer is its source (ADR-2877): on this lane, an
		// endpoint of the owner, named, or the sender's own name, or none. One
		// naming a transport the owner has no endpoint of refuses the batch,
		// checked once per batch.
		if err := checkObservers(ctx, gw, ownerID, batch); err != nil {
			return nil, err
		}
		if err := pub.PublishTelemetry(ctx, batch); err != nil {
			return nil, huma.Error503ServiceUnavailable("publish telemetry")
		}
		out.Body.Accepted.Metrics = len(batch.Metrics)
		out.Body.Accepted.Properties = len(batch.Properties)
		out.Body.Accepted.Events = len(batch.Events)
		out.Body.Accepted.Logs = len(batch.Logs)
		return out, nil
	})
}

// pushLine is one pushed log line as the batch carries it, naming its record
// when it was sent in one (#3739).
func pushLine(l pushLog, of *ogv1.Identity) *ogv1.LogLine {
	line := &ogv1.LogLine{
		Message: l.Message, Source: l.Source, Severity: l.Severity,
		Facility: l.Facility, CorrelationId: l.CorrelationID, Identity: of,
	}
	if !l.TS.IsZero() {
		line.Ts = timestamppb.New(l.TS.UTC())
	}
	return line
}

// pushItems takes a push's values into its batch, each held to its lane's
// catalog, or reports why it was left out.
type pushItems struct {
	reg      collection.Catalog
	batch    *ogv1.TelemetryBatch
	rejected *[]pushRejection
}

// reject leaves one value out, saying which record it was in.
func (t pushItems) reject(of *ogv1.Identity, r pushRejection) {
	if of != nil {
		r.RecordKey = &pushRecordKey{Key: of.GetKey(), Value: of.GetValue()}
	}
	*t.rejected = append(*t.rejected, r)
}

// refuseItem is the refusal of the whole request over one value, saying which
// record it was in.
func refuseItem(of *ogv1.Identity, reason string) error {
	if of != nil {
		reason = recordName(of.GetKey(), of.GetValue()) + ": " + reason
	}
	return huma.Error422UnprocessableEntity(reason)
}

// count is how many values the batch holds.
func (t pushItems) count() int {
	return len(t.batch.Metrics) + len(t.batch.Properties) + len(t.batch.Events)
}

// add takes one set of values: the component's own when identity is nil, else
// one record's, each value naming that record. An error refuses the whole
// request.
func (t pushItems) add(identity *ogv1.Identity, metrics []pushMetric, properties []pushProperty, events []pushEvent) error {
	for _, m := range metrics {
		if rej, ok := reservedRejection(m.Name); ok {
			t.reject(identity, inNamespace(rej, m.Namespace))
			continue
		}
		mt, ok := t.reg.MetricIn(m.Namespace, m.Name)
		if !ok {
			t.reject(identity, pushRejection{
				Namespace: m.Namespace, Name: m.Name, Reason: unregisteredReason(t.reg, m.Namespace, m.Name, "metric"),
			})
			continue
		}
		if rej, ok := classRejection(m.Name, mt.WriterClass, mt.WrittenBy); ok {
			t.reject(identity, inNamespace(rej, m.Namespace))
			continue
		}
		t.batch.Metrics = append(t.batch.Metrics, &ogv1.MetricSample{
			Namespace: m.Namespace, Name: m.Name, Instance: m.Instance, Value: m.Value, Ts: itemTS(m.TS), Identity: identity,
		})
	}

	for _, p := range properties {
		if rej, ok := reservedRejection(p.Name); ok {
			t.reject(identity, inNamespace(rej, p.Namespace))
			continue
		}
		pt, ok := t.reg.PropertyIn(p.Namespace, p.Name)
		if !ok {
			t.reject(identity, pushRejection{
				Namespace: p.Namespace, Name: p.Name, Reason: unregisteredReason(t.reg, p.Namespace, p.Name, "property"),
			})
			continue
		}
		if rej, ok := classRejection(p.Name, pt.WriterClass, pt.WrittenBy); ok {
			t.reject(identity, inNamespace(rej, p.Namespace))
			continue
		}
		if p.Value.v == nil {
			t.reject(identity, pushRejection{
				Namespace: p.Namespace, Name: p.Name, Reason: "no value",
			})
			continue
		}
		raw, err := json.Marshal(p.Value.v)
		if err != nil {
			return refuseItem(identity, "property \""+p.Name+"\": value is not encodable")
		}
		// The same validator the property catalog itself obeys (ADR-0043):
		// data_type shapes the value, the validation schema constrains it.
		if err := key.ValidateValue(pt.DataType, raw, pt.Validation); err != nil {
			return refuseItem(identity, "property \""+p.Name+"\": "+err.Error())
		}
		t.batch.Properties = append(t.batch.Properties, &ogv1.PropertySample{
			Namespace: p.Namespace, Name: p.Name, Instance: p.Instance, ValueJson: string(raw), Ts: itemTS(p.TS), Identity: identity,
		})
	}

	for _, e := range events {
		if rej, ok := reservedRejection(e.Name); ok {
			t.reject(identity, inNamespace(rej, e.Namespace))
			continue
		}
		et, ok := t.reg.EventIn(e.Namespace, e.Name)
		if !ok {
			t.reject(identity, pushRejection{
				Namespace: e.Namespace, Name: e.Name, Reason: unregisteredReason(t.reg, e.Namespace, e.Name, "event"),
			})
			continue
		}
		if rej, ok := classRejection(e.Name, et.WriterClass, nil); ok {
			t.reject(identity, inNamespace(rej, e.Namespace))
			continue
		}
		if e.Message == "" && e.Payload.v == nil {
			t.reject(identity, pushRejection{
				Namespace: e.Namespace, Name: e.Name, Reason: "no content: set message or payload",
			})
			continue
		}
		var payload []byte
		if e.Payload.v != nil {
			raw, err := json.Marshal(e.Payload.v)
			if err != nil {
				return refuseItem(identity, "event \""+e.Name+"\": payload is not encodable")
			}
			if err := key.ValidateValue("json", raw, et.PayloadSchema); err != nil {
				return refuseItem(identity, "event \""+e.Name+"\": "+err.Error())
			}
			payload = raw
		}
		t.batch.Events = append(t.batch.Events, &ogv1.EventSample{
			Namespace: e.Namespace, Name: e.Name, Instance: e.Instance, Message: e.Message, Payload: payload, Ts: itemTS(e.TS), Identity: identity,
		})
	}
	return nil
}

// resolvePushOwner resolves a push's declared component through the fence
// (ADR-0752): first with the telemetry:push scope as both halves, so the push
// grant alone sees its target; on a miss, again with the caller's own
// component read as the read half, only to choose the refusal (outside both,
// the non-disclosing 404; readable but not pushable, the 403).
func resolvePushOwner(ctx context.Context, a *authenticator, gw storage.Gateway, ref string) (string, error) {
	pushScope := a.scopeFor(ctx, "telemetry", "push")
	id, err := gw.ResolveActionTarget(ctx, "component", ref, pushScope, pushScope)
	if errors.Is(err, storage.ErrComponentNotFound) {
		_, err = gw.ResolveActionTarget(ctx, "component", ref, a.scopeFor(ctx, "component", "read"), pushScope)
		if err == nil {
			err = storage.ErrComponentNotFound
		}
	}
	if err != nil {
		return "", mapComponentErr(err)
	}
	return id, nil
}

// reservedRejection refuses a key of the reserved family on every lane, by
// name (#1080, ADR-0161): a native probe key (read from probekeys, the one
// declaration the probes emit from, collection-failed among them) is the
// outpost's own observation, which the console reads as the outpost's, and a
// platform key is the platform's (health, the rollup's verdict, and the
// webhook receiver's counts, #1369). The match is
// case-insensitive and ignores surrounding space, failing closed. The reason
// names the key and who writes it.
func reservedRejection(name string) (pushRejection, bool) {
	c, ok := writerclass.Reserved(name)
	if !ok {
		return pushRejection{}, false
	}
	return pushRejection{Name: name, Reason: writerclass.Refusal(c, name, writerclass.Push, "")}, true
}

// classRejection refuses a registered key whose writer class does not admit a
// push: a calc rule's output, which only that rule writes, named in the reason.
func classRejection(name string, class writerclass.Class, calc *storage.CalcWriter) (pushRejection, bool) {
	if writerclass.Admits(class, writerclass.Push, name) {
		return pushRejection{}, false
	}
	rule := ""
	if calc != nil {
		rule = calc.Rule
	}
	return pushRejection{Name: name, Reason: writerclass.Refusal(class, name, writerclass.Push, rule)}, true
}

// itemTS maps an optional per-item timestamp to the wire: absent stays absent
// (nil), so the batch ts, then ingest time, can fill it downstream. A supplied
// ts survives verbatim (normalized to UTC, the storage timezone).
func itemTS(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t.UTC())
}

// maxListedEndpoints bounds the endpoints an unknown-source refusal lists, so
// a component with many endpoints costs the refusal a fixed size.
const maxListedEndpoints = 10

// checkObservers refuses a batch whose source names a transport that is no
// endpoint on its owner (ADR-2877: an observed row's observer is its source,
// and a source naming a transport claims one of the owner's endpoints, which
// an endpoint is named by, ADR-1133). It is the test liveness makes
// (observerLiveSQL), held at the door, so a push never lands a series every
// owner-level read would treat as a retired observer's. A source naming no
// transport is the sender's own name and lands, as does none. An instance
// names which value of the key a row is (a port, an outlet), so one naming a
// transport names an observer instead and is refused, whatever endpoints the
// owner has: only a probe key keeps its endpoint as its instance
// (instanceLiveSQL), and the push lane may write no probe key, which its
// writer class refuses on its own. The owner's endpoint names are read once,
// and only when the source names a transport, so the cost is per batch,
// never per sample. The refusal names the first
// offender and lists the owner's endpoints, bounded: the caller already
// resolved the owner within its own scope. A batch that carries records may
// not name an endpoint at all (#3633): a pushed record's row is live while its
// relationship is only when its source names no endpoint, and the endpoint's
// driver does not emit a key only the push carries.
func checkObservers(ctx context.Context, gw storage.Gateway, ownerID string, b *ogv1.TelemetryBatch) error {
	named := map[string]*ogv1.Identity{} // each instance, and the record that first names it
	note := func(key, inst string, of *ogv1.Identity) {
		if _, seen := named[inst]; !seen && !probekeys.IsOutpostOnly(key) {
			named[inst] = of
		}
	}
	for _, m := range b.Metrics {
		note(m.GetName(), m.GetInstance(), m.GetIdentity())
	}
	for _, p := range b.Properties {
		note(p.GetName(), p.GetInstance(), p.GetIdentity())
	}
	for _, e := range b.Events {
		note(e.GetName(), e.GetInstance(), e.GetIdentity())
	}
	for _, inst := range slices.Sorted(maps.Keys(named)) {
		if _, ok := transport.ByName(inst); ok {
			return refuseItem(named[inst], fmt.Sprintf(
				"instance %q names a transport, so an endpoint: an endpoint is the value's observer and goes in source (#2885); name a value of the key (a port, an outlet) as the instance, or none for the component as a whole",
				inst))
		}
	}
	if _, ok := transport.ByName(b.GetSource()); !ok {
		return nil
	}
	if carriesRecord(b) {
		return huma.Error422UnprocessableEntity(fmt.Sprintf(
			"source %q names an endpoint, and a record names no endpoint: a record a service pushes is observed by the push, not by an endpoint's driver; name the sender in source, or omit it (#3633)",
			b.GetSource()))
	}
	names, err := gw.ComponentEndpointNames(ctx, ownerID)
	if err != nil {
		return huma.Error500InternalServerError("read the owner's endpoints")
	}
	if !slices.Contains(names, b.GetSource()) {
		return huma.Error422UnprocessableEntity(fmt.Sprintf(
			"source %q names no endpoint on this component: a source naming a transport is the owner's endpoint that observed the batch; name one, name the sender, or omit it; %s",
			b.GetSource(), endpointListing(names)))
	}
	return nil
}

// carriesRecord is whether a batch holds a sample of a record (#3633).
func carriesRecord(b *ogv1.TelemetryBatch) bool {
	for _, m := range b.Metrics {
		if m.GetIdentity() != nil {
			return true
		}
	}
	for _, p := range b.Properties {
		if p.GetIdentity() != nil {
			return true
		}
	}
	for _, e := range b.Events {
		if e.GetIdentity() != nil {
			return true
		}
	}
	return false
}

// endpointListing is the refusal's list of an owner's endpoint names, sorted
// and bounded at maxListedEndpoints.
func endpointListing(names []string) string {
	if len(names) == 0 {
		return "it has no endpoints"
	}
	sorted := slices.Sorted(slices.Values(names))
	shown := sorted
	if len(shown) > maxListedEndpoints {
		shown = shown[:maxListedEndpoints]
	}
	out := "its endpoints: " + strings.Join(shown, ", ")
	if rest := len(sorted) - len(shown); rest > 0 {
		out += fmt.Sprintf(", and %d more", rest)
	}
	return out
}

// unregisteredReason is why a push's name did not resolve on its lane: it is
// registered nowhere, or the name is held on another lane by an operator's row
// that shadows an official one of the same name on this install (#1307), which
// is not "unregistered": the official catalog does hold it. A name in the
// retired og namespace is refused, never mapped to builtin, with the reason
// naming the address to write instead (ADR-0318).
func unregisteredReason(reg collection.Catalog, namespace, name, kind string) string {
	if namespace == storage.NamespaceRetiredOG {
		return fmt.Sprintf("namespace %q is retired: the platform's namespace is %q (ADR-0318); name %s/%s",
			namespace, storage.NamespaceBuiltin, storage.NamespaceBuiltin, name)
	}
	if namespace != "" {
		return fmt.Sprintf("no %s type %q in namespace %q", kind, name, namespace)
	}
	if reg.IsShadowed(name) {
		return "name is shadowed on this install: an operator's row of the same name in another catalog takes it over the official " + kind + " type; name namespace \"builtin\" to reach the official one"
	}
	return "unregistered " + kind + " type name"
}
