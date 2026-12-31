// Package driver holds the declarative driver spec: the versioned, data-not-code
// body a driver row carries (#813). A spec names the transport it rides, the
// inputs an attachment must supply (host, port, credentials as secret
// references), and the three function families one generic engine interprets:
// poll functions (schedule, request, per-sample extraction), listeners
// (instantiation commands, a match rule, the same extraction), and command
// bindings (how a command type actuates over this protocol). The package is a
// leaf like internal/transport: parsing and validation are pure, with catalog
// name resolution injected through the Catalog interface so the storage
// gateway supplies the live catalogs and unit tests supply a map.
package driver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// Catalog resolves the names a spec references against the platform catalogs.
// A nil Catalog validates structure only: that is the parse-time floor, and
// name resolution is explicitly the write gate's job.
type Catalog interface {
	// LaneOf resolves an emitted name to its lane ("metric", "property" or
	// "event", #1145); ok is false for a name no catalog holds.
	LaneOf(name string) (lane string, ok bool)
	// EventPayloadSchema is an event type's payload_schema (nil when it
	// declares none), which an event emit's attributes are held to at write.
	EventPayloadSchema(name string) []byte
	// CommandTypeExists reports whether the command-type catalog holds name.
	CommandTypeExists(name string) bool
	// CommandTarget is the property or metric a command type sets
	// (target_property_type or target_metric_type), by name. Empty for a
	// fire-and-forget command, which sets nothing.
	CommandTarget(name string) string
	// SecretTypeExists reports whether the secret-type catalog holds name.
	SecretTypeExists(name string) bool
	// WriterClass resolves an emitted name's writer class (ADR-0161): a
	// driver emits only a collected key, so a calc rule's output is refused
	// here as a reserved key is refused by name.
	WriterClass(name string) writerclass.Class
}

// Spec is a driver's declarative body. Version gates interpretation: this
// binary speaks version 1, and an unknown version refuses at write rather
// than surprising at collection time.
type Spec struct {
	Version   int              `json:"version"`
	Transport string           `json:"transport,omitempty"`
	Inputs    []Input          `json:"inputs,omitempty"`
	Polls     []Poll           `json:"polls,omitempty"`
	Listeners []Listener       `json:"listeners,omitempty"`
	Commands  []CommandBinding `json:"commands,omitempty"`
	// Unmatched is what becomes of an inbound line on a held session that no
	// listener claims and no exchange is owed (#817): discard (the default;
	// the outpost counts it) or collection-failed (the outpost lands one
	// collection-failed per tick naming how many and the last).
	Unmatched string `json:"unmatched,omitempty"`
	// Session declares the held session's auth step, its terminal replies
	// and its re-probe (#1049); absent, the session has no auth step and
	// every failure is retryable.
	Session *SessionSpec `json:"session,omitempty"`
	// Ladder is the reachability ladder (ADR-0158); absent, the transport
	// registry's defaults.
	Ladder *Ladder `json:"ladder,omitempty"`
	// Stars are the keys worth seeing at a glance (#3069), in display order:
	// each a whole key, spelled as the spec's emits spell it, on the metric or
	// property lane. Consoles read them through ResolveStars.
	Stars []string `json:"stars,omitempty"`
	// Identity is the keys that say which component one is (#4039): its serial
	// number, its hostname, its account, as many as help, in the order a page
	// reads them. Held to the rules stars are, and never a key that is also a
	// star. Empty, the driver has DefaultIdentity.
	Identity []string `json:"identity,omitempty"`
	// Provides and Uses are the relationships the component takes part in
	// (#3624): the types it can be the upstream of, and the types it expects
	// as a downstream, each held to the relationship type catalog
	// (relationships.go).
	Provides []Provide `json:"provides,omitempty"`
	Uses     []Use     `json:"uses,omitempty"`
	// HealthCheck names the poll that shows a service which pushes only on
	// change is still up (#3633), so its silence raises nothing.
	HealthCheck *HealthCheck `json:"health_check,omitempty"`
	// Collector says who collects every endpoint attached through this driver
	// (#3555): outpost (the default, which follows the outpost settings) or
	// server. Declare server only for the rare driver whose endpoint talks to
	// something only the server can reach. An endpoint's own pin still wins.
	Collector string `json:"collector,omitempty"`
}

// The collectors a driver may declare.
const (
	CollectorOutpost = "outpost"
	CollectorServer  = "server"
)

// The unmatched-line policies.
const (
	UnmatchedDiscard          = "discard"
	UnmatchedCollectionFailed = "collection-failed"
	// UnmatchedLog lands each unclaimed message as a log line on the
	// endpoint's component (#1145): raw arrival, ADR-0066.
	UnmatchedLog = "log"
)

// Input is one parameter an attachment must supply. Kind "secret" carries a
// reference to a secret row (by name), never a value; SecretType pins which
// shape of secret satisfies it.
type Input struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"` // string | number | secret
	SecretType string `json:"secret_type,omitempty"`
	Required   bool   `json:"required,omitempty"`
	Default    string `json:"default,omitempty"`
}

// Schedule is a poll function's cadence.
type Schedule struct {
	Every string `json:"every"`
}

// Interval parses the cadence; zero on a malformed value (Validate refuses
// those, so a validated spec never returns zero).
func (s Schedule) Interval() time.Duration {
	d, err := time.ParseDuration(s.Every)
	if err != nil || d < 0 {
		return 0
	}
	return d
}

// Request is what a function sends, shaped by the transport it rides: scalar
// OIDs for an SNMP get, a line for a line protocol, a request for http (its
// method, path, query, headers and body, and the format its answer is read
// in, #902). Exactly the fields the transport needs; an all-empty request is
// refused.
type Request struct {
	Get  []string `json:"get,omitempty"`
	Line string   `json:"line,omitempty"`
	Path string   `json:"path,omitempty"`
	// Method is an http request's method (GET when absent); Query its query
	// parameters and Headers its headers, each value a template a command
	// renders; Body its body, a JSON value rendered in its BodyFormat (json,
	// form, xml, text). Format is how the answer is read (json, xml, html,
	// text), and Namespaces binds the prefixes an xpath over an xml answer
	// names.
	Method     string            `json:"method,omitempty"`
	Query      map[string]string `json:"query,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	Body       json.RawMessage   `json:"body,omitempty"`
	BodyFormat string            `json:"body_format,omitempty"`
	Format     string            `json:"format,omitempty"`
	Namespaces map[string]string `json:"namespaces,omitempty"`
	// Reply is the protocol's answer shape for a line request (#817): over a
	// held session, only a line it matches answers this request, so a push
	// or a stray line is never taken as the answer. Absent, the first line
	// no listener claims answers it.
	Reply *Reply `json:"reply,omitempty"`
	// Retries is how many times a datagram request is sent again when no
	// answer comes (#1037), udp alone: absent, a poll's and the request
	// rung's default (DefaultPollRetries) or a command's
	// (DefaultCommandRetries). The endpoint's timeout bounds the whole
	// exchange, each attempt an equal share of it.
	Retries *int `json:"retries,omitempty"`
	// Paginate is how an http poll's list answer pages (#2789): the engine
	// walks every page in one poll and reads the function's records out of
	// all of them. Absent, the request is one page.
	Paginate *Pagination `json:"paginate,omitempty"`
	// Walk is an snmp poll's table read (#2853): the columns of one table
	// the engine walks, each row an instance of every emit reading a column.
	// Beside a get, the walk and the get are two reads in one task.
	Walk *Walk `json:"walk,omitempty"`
}

// The retry defaults and bound (#1037). A poll or the request rung re-asks
// a lost datagram twice, since asking again is harmless; a command is sent
// once unless its binding declares otherwise, since a command may be
// relative (a volume step) and a lost reply must not send it twice.
const (
	DefaultPollRetries    = 2
	DefaultCommandRetries = 0
	MaxRetries            = 5
)

// RetriesOr is the request's declared retries, else def.
func (r Request) RetriesOr(def int) int {
	if r.Retries == nil {
		return def
	}
	return *r.Retries
}

// validateRetries refuses retries on a transport that does not resend (only
// a datagram is lost silently) or outside 0 to MaxRetries, and over udp a
// request that declares no reply shape: a re-sent datagram draws a reply per
// send, and a reply of any shape could be a late one to an earlier ask, so
// only a declared shape tells this ask's answer from another's.
func validateRetries(transportName, what string, r Request) error {
	if transportName == "udp" && r.Reply == nil {
		return fmt.Errorf("driver: %s over udp declares no reply shape (request.reply): a datagram's answer is told from a late reply to another ask only by its shape", what)
	}
	if r.Retries == nil {
		return nil
	}
	if transportName != "udp" {
		return fmt.Errorf("driver: %s declares retries, which only a udp datagram has (%q resends nothing)", what, transportName)
	}
	if *r.Retries < 0 || *r.Retries > MaxRetries {
		return fmt.Errorf("driver: %s declares %d retries; want 0 to %d", what, *r.Retries, MaxRetries)
	}
	return nil
}

// Reply is a line request's declared answer: the shape of a good answer
// (exactly one of a prefix or a regex) and, optionally, the shape of the
// device's refusal, which answers the request as a failure carrying the
// device's text. A regex is Go RE2 with substring semantics: anchor it
// (^...$) or it also matches any line containing it, a push included.
type Reply struct {
	Prefix string `json:"prefix,omitempty"`
	Regex  string `json:"regex,omitempty"`
	// Field picks a JSON answer by one field (#1034); Correlate names the
	// field of a JSON frame an outpost writes a fresh id into, the answer being
	// the frame that carries it back (websocket, #1034).
	Field     *FieldMatch `json:"field,omitempty"`
	Correlate string      `json:"correlate,omitempty"`
	Error     *Match      `json:"error,omitempty"`
	// any makes the shape match every line (AnyLine), never authored.
	any bool
	// bound marks a reply Correlated made for one exchange: its error shape
	// answers only a frame carrying the exchange's id, and a frame carrying
	// it that the error shape matches is the refusal, not the answer.
	bound bool
}

// AnyLine is the answer shape that takes the first line of any kind, one a
// listener claims included (the listener has it too): a subscribe's
// acknowledgement, which a device may send as a push.
func AnyLine() *Reply { return &Reply{any: true} }

// IsAny reports AnyLine's shape, which asks only that the component answered.
func (r *Reply) IsAny() bool { return r != nil && r.any }

// Accepts reads the declared answer shape against a line; no shape declared
// accepts any line.
func (r *Reply) Accepts(line string) bool {
	if r == nil || r.any {
		return true
	}
	if r.Field != nil {
		return r.Field.matches(line) && !(r.bound && r.Error != nil && r.Error.Matches(line))
	}
	return Match{Prefix: r.Prefix, Regex: r.Regex}.Matches(line)
}

// Fails reports a line matching the declared error shape; a correlated
// exchange's, only one carrying its id.
func (r *Reply) Fails(line string) bool {
	if r == nil || r.Error == nil || !r.Error.Matches(line) {
		return false
	}
	return !r.bound || r.Field.matches(line)
}

// Own reports a line carrying a correlated exchange's id: its answer or its
// refusal, and no other request's.
func (r *Reply) Own(line string) bool {
	return r != nil && r.bound && r.Field.matches(line)
}

// Empty reports whether the request says nothing at all.
func (r Request) Empty() bool {
	return len(r.Get) == 0 && r.Walk == nil && r.Line == "" && r.Path == "" && !r.hasHTTPFields()
}

// Extract locates one emitted value in a response: exactly one of the
// selector kinds of the one extraction primitive (an OID, a regex capture, a
// JSONPath, a key of a key-value body, an XPath over an xml or html answer,
// #902), never a second extractor per format.
type Extract struct {
	OID      string `json:"oid,omitempty"`
	Regex    string `json:"regex,omitempty"`
	JSONPath string `json:"jsonpath,omitempty"`
	Key      string `json:"key,omitempty"`
	XPath    string `json:"xpath,omitempty"`
}

// Transform is the declared minimal shaping applied after extraction: a cast,
// a scale, an enum map. Declared data operations only; the expression engine
// is not a dependency (#603 thin cut).
type Transform struct {
	Cast  string            `json:"cast,omitempty"` // int | float | text
	Scale float64           `json:"scale,omitempty"`
	Map   map[string]string `json:"map,omitempty"`
}

// Emit is one thing a function emits, onto any of the four collected lanes
// (#1145). A metric or a property names its key (the lane resolved from the
// catalogs at write and baked at attach, per ADR-0065's split: the name is
// the signal, the emission is a sample) and where to find its value, with an
// optional transform. An event names its event type and carries a message
// and attributes, rendered into its payload. A log line has no catalog name:
// it declares log instead, with its message, severity, facility, source and
// attributes. Any emit may read its time out of the payload.
type Emit struct {
	Name      string     `json:"name,omitempty"`
	Extract   Extract    `json:"extract,omitzero"`
	Transform *Transform `json:"transform,omitempty"`
	// Message is an event's or a log line's text: a constant or an extract,
	// by default the whole claimed message or answer.
	Message *Field `json:"message,omitempty"`
	// Attributes are an event's payload fields or a log line's attributes,
	// each a constant or an extract; a cast to int or float renders a JSON
	// number, anything else a string.
	Attributes map[string]Field `json:"attributes,omitempty"`
	// Log marks a log line emit.
	Log *LogEmit `json:"log,omitempty"`
	// TS reads the record's time out of the payload; absent, the time it
	// arrived at the outpost.
	TS *TimeField `json:"ts,omitempty"`
}

// LogEmit is what a log line carries beside its message: its severity (an
// extract or a constant, mapped onto RFC 5424's eight levels through
// internal/logline's one alias table), its facility, and its source (by
// default the endpoint's transport).
type LogEmit struct {
	Severity *Field `json:"severity,omitempty"`
	Facility *Field `json:"facility,omitempty"`
	Source   string `json:"source,omitempty"`
}

// Field is one value an emit carries: a constant (Value) or an extract with
// an optional transform, exactly one of the two.
type Field struct {
	Value     string     `json:"value,omitempty"`
	Extract   *Extract   `json:"extract,omitempty"`
	Transform *Transform `json:"transform,omitempty"`
}

// TimeField reads a record's time: an extract, parsed in its layout
// (rfc3339; rfc3164, which carries no year; unix; unix-ms; or go:<a Go
// reference layout>), a time without a zone read in Zone (an IANA name, UTC
// by default).
type TimeField struct {
	Extract Extract `json:"extract"`
	Layout  string  `json:"layout"`
	Zone    string  `json:"zone,omitempty"`
}

// The lanes an emit lands on: three catalogs, and the untyped log line.
// LaneTable is no emit's: it is a complete table read's account of the rows
// it saw (#2886), which the interpreter yields beside the rows' samples.
const (
	LaneMetric   = "metric"
	LaneProperty = "property"
	LaneEvent    = "event"
	LaneLog      = "log"
	LaneTable    = "table"
	// LaneRecordRead is a complete read of a service's record list: the value
	// of every record it listed, never a sample (#3633).
	LaneRecordRead = "record-read"
)

// label names an emit in a refusal: its key, or "log" for a log line.
func (em Emit) label() string {
	if em.Log != nil && em.Name == "" {
		return "log"
	}
	return em.Name
}

// extracts is every extract an emit carries, so a transport's shape check
// reads them all (a severity read by jsonpath is as uninterpretable over a
// line as a metric would be).
func (em Emit) extracts() []Extract {
	out := []Extract{em.Extract}
	fields := []*Field{em.Message}
	if em.Log != nil {
		fields = append(fields, em.Log.Severity, em.Log.Facility)
	}
	for _, k := range sortedKeys(em.Attributes) {
		f := em.Attributes[k]
		fields = append(fields, &f)
	}
	for _, f := range fields {
		if f != nil && f.Extract != nil {
			out = append(out, *f.Extract)
		}
	}
	if em.TS != nil {
		out = append(out, em.TS.Extract)
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Poll is a scheduled ask: send Request every Schedule, extract Emits from
// the response.
type Poll struct {
	Name     string   `json:"name"`
	Schedule Schedule `json:"schedule"`
	Request  Request  `json:"request"`
	// Records and RecordKey read a response about many owners (#1386): see
	// Listener. Records with no record key read a table on the poll's own
	// component (#2886, ADR-2877 point 3): each record is a row, and each
	// row an instance of every emit's type, named by Instance (a jsonpath
	// into the record) when declared, else by its index in the read.
	Records   string         `json:"records,omitempty"`
	RecordKey *RecordKeySpec `json:"record_key,omitempty"`
	Instance  *Extract       `json:"instance,omitempty"`
	// ListsRecords says the poll returns the whole list of a service's
	// records (#3633). A read that gets every page without an error or a cap
	// is then complete, and a record it leaves out is missing. Only on a poll
	// that reads records and names a record_key, and only one such poll for
	// each key.
	ListsRecords bool `json:"lists_records,omitempty"`
	// Expiry is how long after a missing row of the poll's table was last
	// observed it ends (#2887, ADR-2877 point 4): a duration, a minute to a
	// year, declared only on a poll that reads a table; DefaultTableExpiry
	// when absent.
	Expiry string `json:"expiry,omitempty"`
	// Row is what one row of the poll's table is, as an operator counts
	// them (#2889, the architect's ruling of 2026-11-29 on #2910): "outlet",
	// "port". The console names the table's column, its counts and its
	// remove dialog by it, and says "instance" when a poll declares none. A
	// lowercase word of at most MaxRowNoun letters, declared only on a poll
	// that names rows: a table read, or one whose emits declare static
	// instances (`name[instance]`).
	Row string `json:"row,omitempty"`
	// Port says each row of the poll is a port of the component (#3808): the
	// port is named by the row's instance (ge2, 3), its type is the physical
	// side (rj45, iec-outlet) and its protocols the logical side it carries
	// (network, poe, ac_power). Everything the device reports under that
	// instance belongs to the port. Only on a poll that reads a table.
	Port *PortDecl `json:"port,omitempty"`
	// PortOf says which port each row of the poll belongs to (#3808): an
	// LLDP neighbor row, named by its own index, belongs to the port whose
	// Lookup value equals Key evaluated over the row. Only on a poll that
	// reads a table, and never beside Port.
	PortOf *PortOfDecl `json:"port_of,omitempty"`
	// MinInterval is the fastest a settle watch may read the poll (#2891):
	// a delivered command whose target the poll emits reads it every second
	// until it settles, never faster than this. A duration above zero and no
	// slower than the poll's schedule; absent, a watch reads every second.
	MinInterval string `json:"min_interval,omitempty"`
	Emits       []Emit `json:"emits"`
}

// MinIntervalOr is the poll's declared min_interval, zero when it declares
// none (Validate refuses a malformed one).
func (p Poll) MinIntervalOr() time.Duration {
	d, err := time.ParseDuration(p.MinInterval)
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

// The bounds of a table's expiry (ADR-2877 point 4, current-best): seven
// days when a table declares none, the age-out the unmatched records and
// the unclaimed sources hold to, and a minute to a year when it does.
const (
	DefaultTableExpiry = 7 * 24 * time.Hour
	MinTableExpiry     = time.Minute
	MaxTableExpiry     = 365 * 24 * time.Hour
)

// ReadsTable reports whether the poll reads a table on its own component
// (#2886, #2853): records with no record key, or an snmp walk.
func (p Poll) ReadsTable() bool {
	return (p.Records != "" && p.RecordKey == nil) || p.Request.Walk != nil
}

// ReadsIdentifiedTable reports whether the poll reads an identified table
// (ADR-2865, amending ADR-2877 point 11): records with a record key and an
// instance, each record a row of the table of the owner its key names.
// No complete read is accounted for it, so its rows take no expiry.
func (p Poll) ReadsIdentifiedTable() bool {
	return p.Records != "" && p.RecordKey != nil && p.Instance != nil
}

// ExpiryOr is the poll's table expiry: the declared one, else
// DefaultTableExpiry, and the default on a malformed value too (Validate
// refuses those, so a validated spec never reads one).
func (p Poll) ExpiryOr() time.Duration {
	if d, err := time.ParseDuration(p.Expiry); err == nil && d >= MinTableExpiry && d <= MaxTableExpiry {
		return d
	}
	return DefaultTableExpiry
}

// validateExpiry holds a poll's expiry to its shape. Pure.
func validateExpiry(p Poll) error {
	if p.Expiry == "" {
		return nil
	}
	if !p.ReadsTable() {
		return fmt.Errorf("driver: poll %q declares an expiry and reads no table: an expiry says when a missing row of a table ends, so declare it on a poll reading records with no record_key, or a walk", p.Name)
	}
	d, err := time.ParseDuration(p.Expiry)
	if err != nil || d < MinTableExpiry || d > MaxTableExpiry {
		return fmt.Errorf("driver: poll %q expiry %q is not a duration of %v to %v (e.g. 168h)", p.Name, p.Expiry, MinTableExpiry, MaxTableExpiry)
	}
	return nil
}

// MaxRowNoun is the longest a poll's row noun may be: a word the console
// fits in a column header and a sentence.
const MaxRowNoun = 20

// validateRow holds a poll's row noun to its shape: a lowercase word of at
// most MaxRowNoun letters, on a poll that names rows (a table read, or an
// emit of a static instance). A poll that reads a table (a walk, or records
// with no record key) must declare it (#3092), so the console groups the
// table's instances by a declared noun. Pure.
func validateRow(p Poll) error {
	if p.Row == "" {
		if p.ReadsTable() {
			return fmt.Errorf("driver: poll %q reads a table and declares no row: a row noun says what one row of the table is (outlet, port), so declare row on the poll", p.Name)
		}
		return nil
	}
	if len(p.Row) > MaxRowNoun {
		return fmt.Errorf("driver: poll %q row %q is longer than %d letters: a row noun is one short word (outlet, port)", p.Name, p.Row, MaxRowNoun)
	}
	for _, c := range p.Row {
		if c < 'a' || c > 'z' {
			return fmt.Errorf("driver: poll %q row %q is not one lowercase word: a row noun is letters a to z alone (outlet, port)", p.Name, p.Row)
		}
	}
	if !p.ReadsTable() && !p.ReadsIdentifiedTable() && !emitsStatic(p.Emits) {
		return fmt.Errorf("driver: poll %q declares a row and names no rows: a row noun says what one row of a table is, so declare it on a poll reading a table, or one whose emits declare static instances (name[instance])", p.Name)
	}
	return nil
}

// emitsStatic is whether any of emits declares a static instance. Pure.
func emitsStatic(emits []Emit) bool {
	for _, e := range emits {
		if _, instance, err := SplitEmitName(e.Name); err == nil && instance != "" {
			return true
		}
	}
	return false
}

// RecordKeySpec is a function's record key (#1386, ADR-1282, #3633): the match key (a
// registered property type, such as a cloud service's room id) and the
// extract that reads its value off each record. Every metric, property and
// event a record yields carries the identity it read, which the server
// resolves only against the bindings of the managing component the batch is confined
// to; a log line carries none.
type RecordKeySpec struct {
	Key     string  `json:"key"`
	Extract Extract `json:"extract"`
}

// Identity is a resolved identity: the match key and the value a record
// carried for it.
type Identity struct {
	Key, Value string
}

// Match classifies an unsolicited inbound payload to its listener: exactly
// one of a literal prefix or a regex. A listener's match may also name a
// server-sent event (Event) and claim JSON data by a field (Field) (#1038),
// which only the router reads (MatchesMessage).
type Match struct {
	Prefix string      `json:"prefix,omitempty"`
	Regex  string      `json:"regex,omitempty"`
	Event  string      `json:"event,omitempty"`
	Field  *FieldMatch `json:"field,omitempty"`
	// Header claims a push transport's message by one of its headers (a
	// webhook sender's event-type header, #1024), beside its data rule.
	Header *HeaderMatch `json:"header,omitempty"`
}

// Listener is a declared wait: Arm holds the instantiation commands sent on
// session establish and re-sent on every recover (plumbing, not recorded
// command rows, per the #603 ruling), Match claims inbound payloads, and
// Emits extract from a claimed one.
type Listener struct {
	Name  string   `json:"name"`
	Arm   []string `json:"arm,omitempty"`
	Match Match    `json:"match"`
	// Records is a dotted JSON path (the jsonpath grammar) to an array in a
	// JSON body (#1386): each element is one record, read as its own payload,
	// and the function's emits and identity read once per record. Absent,
	// the whole payload is the one record.
	Records string `json:"records,omitempty"`
	// RecordKey names how each record is found in the service (#1386, #3633);
	// absent, samples carry none and land on the managing component as before.
	RecordKey *RecordKeySpec `json:"record_key,omitempty"`
	Emits     []Emit         `json:"emits"`
	// Log is whether a message this listener claims also lands as its raw
	// log line (decision 5 of #1146): true when absent, on a push transport
	// alone, so the component's own words stay searchable; false where a
	// driver fully maps a high-volume message.
	Log *bool `json:"log,omitempty"`
}

// CommandBinding declares how one command type actuates over this protocol,
// and how a command of it settles. Transform shapes the intended value on its
// way out, the inverse of an emit's transform on the way in (#1429): a device
// that reports a percentage is read with scale 0.01 and written with scale
// 100, so the canon (a ratio) is what the platform holds either side. Only
// scale is declared outbound; a response settle's reply is read back through
// the same scale, so it compares to the intended value in its own units.
type CommandBinding struct {
	CommandType string     `json:"command_type"`
	Request     Request    `json:"request"`
	Transform   *Transform `json:"transform,omitempty"`
	Settle      *Settle    `json:"settle,omitempty"`
}

// Settle declares what settles a command: the device's reply to it
// (from: response), or the next observation of the command type's target
// (from: observe, the default). A response settle reads the reply with
// exactly one of Extract (the reply carries the new value, compared to the
// intended one) or Success (the reply only confirms).
type Settle struct {
	From    string   `json:"from,omitempty"`
	Extract *Extract `json:"extract,omitempty"`
	Success *Match   `json:"success,omitempty"`
}

// The settle sources.
const (
	SettleFromObserve  = "observe"
	SettleFromResponse = "response"
)

// ReplyVerdict is a binding's reading of a device's reply. Judged is false
// when the binding settles on observation, so the reply decides nothing.
type ReplyVerdict struct {
	Judged    bool
	Succeeded bool
	HasValue  bool
	Value     string
}

// JudgeReply reads a device's reply to a command the way the binding's
// settle declares: a value extracted (Succeeded when it is found), or a
// confirmation matched.
func (b CommandBinding) JudgeReply(reply string) ReplyVerdict {
	st := b.Settle
	if st == nil || st.From != SettleFromResponse {
		return ReplyVerdict{}
	}
	if st.Extract != nil {
		v, err := locate(*st.Extract, b.replyPayload(reply))
		if err != nil {
			return ReplyVerdict{Judged: true}
		}
		if b.Transform != nil && b.Transform.Scale != 0 {
			// The reply is in the device's units; the intended value it is
			// compared to is in the canon's (#1429).
			f, perr := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if perr != nil {
				return ReplyVerdict{Judged: true}
			}
			v = strconv.FormatFloat(scaled(f, 1/b.Transform.Scale), 'f', -1, 64)
		}
		return ReplyVerdict{Judged: true, Succeeded: true, HasValue: true, Value: v}
	}
	if st.Success != nil {
		return ReplyVerdict{Judged: true, Succeeded: matches(*st.Success, reply)}
	}
	return ReplyVerdict{Judged: true}
}

// replyPayload is a reply in the forms its binding reads it: a line as text,
// an http answer in its request's declared format.
func (b CommandBinding) replyPayload(reply string) Payload {
	if b.Request.Path == "" {
		// A line or a frame: text a regex reads, a JSON one a jsonpath too.
		return Payload{Text: reply, JSON: []byte(reply)}
	}
	p := HTTPPayload([]byte(reply), &b.Request)
	p.docs = &parsedDocs{}
	return p
}

// matches applies a Match rule to a line.
func matches(m Match, line string) bool { return m.Matches(line) }

// Matches applies the rule to a line: the literal prefix, or the regex
// (Go RE2, substring semantics; compiled once and reused).
func (m Match) Matches(line string) bool {
	if m.Prefix != "" {
		return strings.HasPrefix(line, m.Prefix)
	}
	if m.Regex == "" {
		return false
	}
	re, err := compiled(m.Regex)
	return err == nil && re.MatchString(line)
}

// compiledPatterns caches every compiled regex by its pattern: a held
// session's reader matches each inbound line against the listeners and the
// reply shapes, and a spec's patterns are a small fixed set, so each is
// compiled once for the life of the process.
var (
	compiledPatterns sync.Map // pattern -> *regexp.Regexp
	compileCount     atomic.Int64
)

func compiled(pattern string) (*regexp.Regexp, error) {
	if re, ok := compiledPatterns.Load(pattern); ok {
		return re.(*regexp.Regexp), nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	compileCount.Add(1)
	actual, _ := compiledPatterns.LoadOrStore(pattern, re)
	return actual.(*regexp.Regexp), nil
}

// validateReply refuses a reply shape on a request with no line, or a
// malformed one.
func validateReply(transportName, what string, req Request) error {
	if req.Reply == nil {
		return nil
	}
	// A reply shape picks an answer out of what a held session reads: a
	// line, or a websocket's frame (a line or a JSON body). An http request
	// is answered by its own response.
	if IsHTTP(transportName) || (req.Line == "" && !(IsWebSocket(transportName) && len(req.Body) > 0)) {
		return fmt.Errorf("driver: %s declares a reply shape, which only a line or a frame request has", what)
	}
	rep := req.Reply
	kinds := 0
	for _, set := range []bool{rep.Prefix != "", rep.Regex != "", rep.Field != nil, rep.Correlate != ""} {
		if set {
			kinds++
		}
	}
	if kinds != 1 {
		return fmt.Errorf("driver: %s reply declares %d shapes; want one of a prefix, a regex, a field or a correlate", what, kinds)
	}
	switch {
	case rep.Correlate != "" && (!IsWebSocket(transportName) || len(req.Body) == 0):
		return fmt.Errorf("driver: %s reply correlates by %s, which needs a JSON object frame (a websocket body)", what, rep.Correlate)
	case rep.Field != nil:
		if err := validateListenerMatch(what+" reply", Match{Field: rep.Field}, "", nil); err != nil {
			return err
		}
	case rep.Correlate == "":
		if err := validateMatch(what+" reply", Match{Prefix: rep.Prefix, Regex: rep.Regex}); err != nil {
			return err
		}
	}
	if req.Reply.Error != nil {
		return validateMatch(what+" reply error shape", *req.Reply.Error)
	}
	return nil
}

// argRefs lists a template's references.
func argRefs(s string) []string {
	var out []string
	for _, m := range argPattern.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

// validateSettle refuses a malformed settle declaration; httpBinding reads
// the reply as an http answer.
func validateSettle(c CommandBinding, httpBinding bool, cat Catalog) error {
	st := c.Settle
	if st == nil {
		return nil
	}
	switch st.From {
	case "", SettleFromObserve:
		if st.Extract != nil || st.Success != nil {
			return fmt.Errorf("driver: command binding %q settles on observe, which reads no reply (drop extract and success)", c.CommandType)
		}
		return nil
	case SettleFromResponse:
	default:
		return fmt.Errorf("driver: command binding %q settles from %q; want response or observe", c.CommandType, st.From)
	}
	// A command with nothing to read back may still say that the reply decides
	// it (#4494); with no value to compare, the reply can only confirm.
	if cat != nil && cat.CommandTarget(c.CommandType) == "" && st.Extract != nil {
		return fmt.Errorf("driver: command %q sets no value, so its reply has nothing to be compared with: use success, not extract", c.CommandType)
	}
	if (st.Extract == nil) == (st.Success == nil) {
		return fmt.Errorf("driver: command binding %q settles from its response and needs exactly one of extract or success", c.CommandType)
	}
	if st.Extract != nil {
		if httpBinding {
			// An http reply is read in its request's format, by any selector
			// that format admits (#902).
			if err := validateExtract(c.CommandType, Emit{Name: "settle", Extract: *st.Extract}); err != nil {
				return err
			}
			return checkHTTPEmit(fmt.Sprintf("command binding %q settle", c.CommandType), *st.Extract, c.Request)
		}
		// A reply is a line of text, so a regex is the extractor that applies.
		if st.Extract.Regex == "" || st.Extract.OID != "" || st.Extract.JSONPath != "" || st.Extract.Key != "" || st.Extract.XPath != "" {
			return fmt.Errorf("driver: command binding %q extracts its reply's value with a regex", c.CommandType)
		}
		if _, err := regexp.Compile(st.Extract.Regex); err != nil {
			return fmt.Errorf("driver: command binding %q has an uncompilable reply regex: %v", c.CommandType, err)
		}
		return nil
	}
	return validateMatch(fmt.Sprintf("command binding %q settle", c.CommandType), *st.Success)
}

// Parse decodes a spec, refusing unknown fields: a typo authors nothing
// (reject-not-project at the authoring door).
func Parse(raw []byte) (*Spec, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var s Spec
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("driver: parse spec: %w", err)
	}
	return &s, nil
}

// Validate refuses a spec that cannot be interpreted, naming the fault. With
// a Catalog it also resolves every referenced name (emitted samples, command
// types, secret types); with nil it checks structure only.
func (s *Spec) Validate(cat Catalog) error {
	if s.Version != 1 {
		return fmt.Errorf("driver: spec version %d unsupported (this binary speaks version 1)", s.Version)
	}
	if s.PushedOnly() && len(s.Provides) > 0 {
		return s.validatePushedOnly(cat)
	}
	if s.Transport == "" {
		return fmt.Errorf("driver: spec names no transport (only a driver that just receives pushes has none: it declares provides, and no poll, listener or command)")
	}
	if _, ok := transport.ByName(s.Transport); !ok {
		return fmt.Errorf("driver: unknown transport %q", s.Transport)
	}
	if len(s.Polls) == 0 && len(s.Listeners) == 0 && len(s.Commands) == 0 {
		return fmt.Errorf("driver: spec declares no function of any family")
	}
	switch s.Unmatched {
	case "", UnmatchedDiscard, UnmatchedCollectionFailed, UnmatchedLog:
	default:
		return fmt.Errorf("driver: unmatched policy %q; want discard, collection-failed or log", s.Unmatched)
	}

	switch s.Collector {
	case "", CollectorOutpost, CollectorServer:
	default:
		return fmt.Errorf("driver: collector %q; want outpost or server", s.Collector)
	}

	inputs := map[string]bool{}
	for i, in := range s.Inputs {
		if in.Name == "" {
			return fmt.Errorf("driver: input %d has no name", i)
		}
		if inputs[in.Name] {
			return fmt.Errorf("driver: duplicate input %q", in.Name)
		}
		inputs[in.Name] = true
		switch in.Kind {
		case "string", "number":
			if in.SecretType != "" {
				return fmt.Errorf("driver: input %q is not a secret and cannot carry secret_type", in.Name)
			}
		case "secret":
			if in.SecretType == "" {
				return fmt.Errorf("driver: secret input %q needs a secret_type", in.Name)
			}
			if cat != nil && !cat.SecretTypeExists(in.SecretType) {
				return fmt.Errorf("driver: secret input %q references unknown secret type %q", in.Name, in.SecretType)
			}
		default:
			return fmt.Errorf("driver: input %q has unknown kind %q", in.Name, in.Kind)
		}
	}

	if transport.IsPush(s.Transport) {
		if err := s.validatePush(); err != nil {
			return err
		}
	}

	functions := map[string]bool{}
	lists := map[string]string{} // record key to the poll that lists its records
	for _, p := range s.Polls {
		if p.Name == "" {
			return fmt.Errorf("driver: a poll function has no name")
		}
		if functions[p.Name] {
			return fmt.Errorf("driver: duplicate function name %q", p.Name)
		}
		functions[p.Name] = true
		if d, err := time.ParseDuration(p.Schedule.Every); err != nil || d <= 0 {
			return fmt.Errorf("driver: poll %q has an uninterpretable schedule %q", p.Name, p.Schedule.Every)
		}
		if p.Request.Empty() {
			return fmt.Errorf("driver: poll %q has an empty request", p.Name)
		}
		if p.MinInterval != "" {
			d, err := time.ParseDuration(p.MinInterval)
			if err != nil || d <= 0 {
				return fmt.Errorf("driver: poll %q has an uninterpretable min_interval %q: a duration above zero", p.Name, p.MinInterval)
			}
			if d > p.Schedule.Interval() {
				return fmt.Errorf("driver: poll %q min_interval %q is slower than its schedule %q: a watch only ever reads faster", p.Name, p.MinInterval, p.Schedule.Every)
			}
		}
		// Validate each emit first (exactly one extractor, a known name, a
		// compilable regex), then bind the request and extractors to the
		// transport: a spec that cannot be interpreted (an snmp poll with no
		// OIDs, a tcp emit that locates by oid/key/jsonpath, a poll on a
		// transport with no wired fetcher) refuses at authoring time rather than
		// faulting on every tick forever (ADR-0135). Shape runs after the
		// per-emit check so a malformed extractor names the extractor fault, not
		// the transport one.
		if err := validateEmits("poll", p.Name, p.Emits, cat); err != nil {
			return err
		}
		if err := validateTable(p); err != nil {
			return err
		}
		if err := validateExpiry(p); err != nil {
			return err
		}
		if err := validateRecordKey("poll", p.Name, p.RecordKey, p.Records, p.Emits, cat); err != nil {
			return err
		}
		if p.ListsRecords {
			if p.Records == "" || p.RecordKey == nil {
				return fmt.Errorf("driver: poll %q declares lists_records, which says it lists every record of a service; declare records and a record_key", p.Name)
			}
			if first, dup := lists[p.RecordKey.Key]; dup {
				return fmt.Errorf("driver: poll %q and poll %q both declare lists_records for record_key %q; only one poll lists the records of a key", first, p.Name, p.RecordKey.Key)
			}
			lists[p.RecordKey.Key] = p.Name
		}
		if p.Records != "" && (!IsHTTP(s.Transport) || p.Request.FormatOf() != FormatJSON) {
			return fmt.Errorf("driver: poll %q declares records, which read an array out of a JSON body; a %s answer is not one (records ride an http poll of format json)", p.Name, pollAnswer(s.Transport, p.Request))
		}
		if p.Request.Walk != nil && s.Transport != "snmp" {
			return fmt.Errorf("driver: poll %q declares a walk, which reads an snmp table; a %s poll has none (walk rides an snmp poll)", p.Name, s.Transport)
		}
		if p.Request.Paginate != nil && p.Records == "" {
			return fmt.Errorf("driver: poll %q paginates, which gathers the records of every page; declare records, the array each page carries", p.Name)
		}
		if IsWebSocket(s.Transport) {
			if err := validateFrameRequest(fmt.Sprintf("poll %q", p.Name), p.Request); err != nil {
				return err
			}
		} else if err := validateHTTPFieldsOff(s.Transport, fmt.Sprintf("poll %q", p.Name), p.Request); err != nil {
			return err
		}
		if IsHTTP(s.Transport) {
			if err := validateHTTPRequest(fmt.Sprintf("poll %q", p.Name), p.Request, false, s.Session); err != nil {
				return err
			}
		}
		if err := validateReply(s.Transport, fmt.Sprintf("poll %q", p.Name), p.Request); err != nil {
			return err
		}
		if err := validateRetries(s.Transport, fmt.Sprintf("poll %q", p.Name), p.Request); err != nil {
			return err
		}
		if err := checkPollShape(s.Transport, p); err != nil {
			return err
		}
		// Last, so a table read on a transport that cannot read one is told so
		// before it is told to declare a row.
		if err := validateRow(p); err != nil {
			return err
		}
		if err := validatePort(p); err != nil {
			return err
		}
	}
	if err := validatePortLookups(s.Polls); err != nil {
		return err
	}
	for _, l := range s.Listeners {
		if l.Name == "" {
			return fmt.Errorf("driver: a listener has no name")
		}
		if functions[l.Name] {
			return fmt.Errorf("driver: duplicate function name %q", l.Name)
		}
		functions[l.Name] = true
		var stream *Request
		if l.Log != nil && !transport.IsPush(s.Transport) {
			return fmt.Errorf("driver: listener %q declares log, which keeps or drops a claimed message's raw log line on a push transport alone; a %s listener lands only its emits", l.Name, s.Transport)
		}
		switch {
		case transport.IsPush(s.Transport):
			// A push transport's sender posts on its own: there is no
			// upstream to arm, and the body is read in the session's format.
			if len(l.Arm) > 0 {
				return fmt.Errorf("driver: listener %q declares arm, and a push transport's sender has no upstream to send it on", l.Name)
			}
			stream = &Request{Format: s.Session.Webhook.FormatOf()}
		case IsHTTP(s.Transport):
			// Over http a listener rides the session's server-sent events
			// stream (#1038), which has no upstream to arm.
			if s.Session == nil || s.Session.Stream == nil {
				return fmt.Errorf("driver: listener %q rides %s, whose listen path is a server-sent events stream; declare session.stream", l.Name, s.Transport)
			}
			if len(l.Arm) > 0 {
				return fmt.Errorf("driver: listener %q declares arm, and a server-sent events stream has no upstream to send it on", l.Name)
			}
			if err := validateStreamShape(s.Session.Stream); err != nil {
				return err
			}
			stream = s.Session.Stream
		case !canListen(s.Transport):
			return fmt.Errorf("driver: listener %q rides %q, which has no listen path (a listener runs over a held line session, a udp socket or an http stream), so no outpost would run it", l.Name, s.Transport)
		}
		for i, a := range l.Arm {
			if strings.ContainsAny(a, "\r\n") {
				return fmt.Errorf("driver: listener %q arm %d carries a line break; each arm is sent as one line (one frame over a websocket), so write it compact", l.Name, i+1)
			}
		}
		if err := validateListenerMatch(fmt.Sprintf("listener %q", l.Name), l.Match, s.Transport, stream); err != nil {
			return err
		}
		if err := validateEmits("listener", l.Name, l.Emits, cat); err != nil {
			return err
		}
		if err := validateRecordKey("listener", l.Name, l.RecordKey, l.Records, l.Emits, cat); err != nil {
			return err
		}
		if l.Records != "" && (stream == nil || stream.FormatOf() != FormatJSON) {
			body := s.Transport + " message"
			if stream != nil {
				body = stream.FormatOf() + " body"
			}
			return fmt.Errorf("driver: listener %q declares records, which read an array out of a JSON body; a %s is not one (records ride a webhook or an http stream of format json)", l.Name, body)
		}
		if stream != nil && l.RecordKey != nil {
			what := fmt.Sprintf("listener %q record_key %q", l.Name, l.RecordKey.Key)
			var err error
			if transport.IsPush(s.Transport) {
				err = checkWebhookEmit(what, l.RecordKey.Extract, stream.FormatOf())
			} else {
				err = checkHTTPEmit(what, l.RecordKey.Extract, *stream)
			}
			if err != nil {
				return err
			}
		}
		if stream != nil {
			for _, e := range l.Emits {
				for _, ex := range e.extracts() {
					what := fmt.Sprintf("listener %q emit %q", l.Name, e.label())
					var err error
					if transport.IsPush(s.Transport) {
						err = checkWebhookEmit(what, ex, stream.FormatOf())
					} else {
						err = checkHTTPEmit(what, ex, *stream)
					}
					if err != nil {
						return err
					}
				}
			}
		}
	}
	if err := s.validateTLSInputs(); err != nil {
		return err
	}
	if err := s.validateUDPInputs(); err != nil {
		return err
	}
	if err := s.validateSession(); err != nil {
		return err
	}
	if err := s.validateLadder(); err != nil {
		return err
	}
	// A held session is held for an endpoint's poll and listen tasks; command
	// bindings derive none. Commands that ride only a held session (the driver
	// declares one, or the transport has no stateless line) need a poll or a
	// listener to hold it, or they could never run (#1049).
	if IsHTTP(s.Transport) && len(s.Polls) == 0 && len(s.Listeners) == 0 && s.Session.IsCredentialed() {
		// A credential reaches an outpost only with a task (#902): a credentialed
		// http driver with commands alone could never authenticate one.
		return fmt.Errorf("driver: a credentialed http driver needs a poll or a listener to carry its credential to the outpost; its commands alone derive no task")
	}
	if !IsHTTP(s.Transport) && len(s.Polls) == 0 && len(s.Listeners) == 0 && (s.Session != nil || (isLineTransport(s.Transport) && s.Transport != "tcp")) {
		return fmt.Errorf("driver: commands that ride only a held session need a poll or a listener to hold it")
	}

	bindings := map[string]bool{}
	for _, c := range s.Commands {
		if c.CommandType == "" {
			return fmt.Errorf("driver: a command binding names no command type")
		}
		if bindings[c.CommandType] {
			return fmt.Errorf("driver: duplicate command binding for %q", c.CommandType)
		}
		bindings[c.CommandType] = true
		if cat != nil && !cat.CommandTypeExists(c.CommandType) {
			return fmt.Errorf("driver: command binding references unknown command type %q", c.CommandType)
		}
		if c.Request.Empty() {
			return fmt.Errorf("driver: command binding %q has an empty request", c.CommandType)
		}
		if c.Request.Walk != nil {
			return fmt.Errorf("driver: command binding %q declares a walk, which only an snmp poll reads", c.CommandType)
		}
		if c.Transform != nil {
			if err := validateCommandTransform(c.CommandType, *c.Transform); err != nil {
				return err
			}
		}
		// Only the line-protocol actuation wire exists today (over a line
		// transport, or as a datagram over udp, #1037), so a binding on a
		// transport it cannot reach refuses at write rather than dispatching a
		// request no outpost can send.
		if !isLineTransport(s.Transport) && s.Transport != "udp" && !IsHTTP(s.Transport) {
			return fmt.Errorf("driver: command binding %q rides transport %q, which has no actuation wire (only the line transports, udp and http actuate today)", c.CommandType, s.Transport)
		}
		if err := validateRetries(s.Transport, fmt.Sprintf("command binding %q", c.CommandType), c.Request); err != nil {
			return err
		}
		what := fmt.Sprintf("command binding %q", c.CommandType)
		if IsWebSocket(s.Transport) {
			if err := validateFrameRequest(what, c.Request); err != nil {
				return err
			}
			if err := validateFrameSettle(c, cat); err != nil {
				return err
			}
			if err := validateReply(s.Transport, what, c.Request); err != nil {
				return err
			}
			refs, err := httpTemplateRefs(c.Request)
			if err != nil {
				return fmt.Errorf("driver: %s %v", what, err)
			}
			for _, tpl := range append(refs, argRefs(c.Request.Line)...) {
				if tpl != "value" && !strings.HasPrefix(tpl, "arg.") {
					return fmt.Errorf("driver: command binding %q references unknown template field %q", c.CommandType, tpl)
				}
			}
			continue
		}
		if err := validateHTTPFieldsOff(s.Transport, what, c.Request); err != nil {
			return err
		}
		if IsHTTP(s.Transport) {
			if err := validateHTTPRequest(what, c.Request, true, s.Session); err != nil {
				return err
			}
			if err := validateSettle(c, true, cat); err != nil {
				return err
			}
			continue
		}
		if c.Request.Line == "" {
			return fmt.Errorf("driver: command binding %q on %s needs a line request", c.CommandType, s.Transport)
		}
		if err := validateSettle(c, false, cat); err != nil {
			return err
		}
		if err := validateReply(s.Transport, fmt.Sprintf("command binding %q", c.CommandType), c.Request); err != nil {
			return err
		}
		// Template references are checked at write: only ${value} (the
		// intended value) and ${arg.key} (an issue param) render, so a typo
		// refuses here rather than half-rendering at actuation.
		for _, tpl := range []string{c.Request.Line, c.Request.Path} {
			for _, m := range argPattern.FindAllStringSubmatch(tpl, -1) {
				ref := m[1]
				if ref != "value" && !strings.HasPrefix(ref, "arg.") {
					return fmt.Errorf("driver: command binding %q references unknown template field %q", c.CommandType, ref)
				}
			}
		}
	}
	if err := s.validateKeyLists(cat); err != nil {
		return err
	}
	if err := s.validateRelationships(cat); err != nil {
		return err
	}
	if err := s.validateHealthCheck(); err != nil {
		return err
	}
	if err := s.validateSNMPCommunity(); err != nil {
		return err
	}
	return nil
}

// pollAnswer names what a poll's answer is, for a refusal: an http
// response's format, or the transport's own answer.
func pollAnswer(tr string, r Request) string {
	if IsHTTP(tr) {
		return r.FormatOf()
	}
	return tr
}

// validateTable holds a poll's table read to its shape (#2886, ADR-2877
// points 3 and 11 as ADR-2865 amends point 11): an instance key names a row of
// records, so it needs records and reads its record's JSON by one jsonpath; a
// poll declaring an identity as well reads an identified table, each record
// fanned out to its owner as a row of that owner's; and a table poll's emit
// names no static instance, since the row is its instance. Pure.
func validateTable(p Poll) error {
	if p.Instance != nil && p.Request.Walk != nil {
		// A walk's rows are named by one of its columns (#2853), checked
		// with the walk's shape (validateWalk).
		return nil
	}
	if p.Instance != nil {
		if p.Records == "" {
			return fmt.Errorf("driver: poll %q declares an instance and no records: an instance names each record of a table, so declare records, the array of rows (or, over snmp, a walk)", p.Name)
		}
		if p.Instance.JSONPath == "" || p.Instance.count() != 1 {
			return fmt.Errorf("driver: poll %q instance reads a row's name by one jsonpath into its record (instance: { jsonpath: <field> })", p.Name)
		}
	}
	if p.Records == "" || p.RecordKey != nil {
		return nil
	}
	for _, em := range p.Emits {
		if _, instance, err := SplitEmitName(em.Name); err == nil && instance != "" {
			return fmt.Errorf("driver: poll %q emit %q names an instance, and a table poll lands each emit at its row's instance; drop the suffix", p.Name, em.Name)
		}
	}
	return nil
}

// validateRecordKey holds a function's record key and records to their shape
// (#1386, ADR-1282): the record key names a key and reads it through exactly
// one extract, records is a dotted path with no empty step, and a function
// reading records with any sample emit declares a record key. With a
// catalog the key must be a registered property type a driver may write (a
// collected key, ADR-0161), since the server resolves it against bindings
// keyed by property type; without one, structure only. The transport binding
// of the record key's extract is the caller's, as an emit's is.
func validateRecordKey(family, fn string, id *RecordKeySpec, records string, emits []Emit, cat Catalog) error {
	if records != "" && id == nil && family != "poll" {
		// Without a record key every record's samples would land on one
		// managing component series, each record overwriting the last. A poll's
		// records with no identity are a table instead (validateTable): a
		// complete read of every row, which a pushed message is not.
		for _, em := range emits {
			if em.Log == nil {
				return fmt.Errorf("driver: %s %q declares records and emits %q with no record_key, so every record would land on the one managing component series; declare a record_key, or emit only log lines", family, fn, em.Name)
			}
		}
	}
	if records != "" {
		for _, step := range strings.Split(records, ".") {
			if step == "" {
				return fmt.Errorf("driver: %s %q records %q has an empty step; write a dotted path of object keys to the array", family, fn, records)
			}
		}
	}
	if id == nil {
		return nil
	}
	// An identified record fans out to the owner its identity's binding
	// names (ADR-1282); its row, if it is one, is named by the poll's
	// instance key (ADR-2865), never by an emit's static suffix: refused.
	for _, em := range emits {
		if _, instance, err := SplitEmitName(em.Name); err == nil && instance != "" {
			return fmt.Errorf("driver: %s %q emit %q names an instance, and an identified function fans each record out to its owner's own value; drop the instance or the record_key", family, fn, em.Name)
		}
	}
	if strings.TrimSpace(id.Key) == "" {
		return fmt.Errorf("driver: %s %q record_key names no key (a registered property type)", family, fn)
	}
	if err := emittable(id.Key); err != nil {
		return fmt.Errorf("driver: %s %q record_key may not be keyed by %w", family, fn, err)
	}
	if n := id.Extract.count(); n != 1 {
		return fmt.Errorf("driver: %s %q record_key %q needs exactly one extract kind, has %d", family, fn, id.Key, n)
	}
	if id.Extract.Regex != "" {
		if _, err := regexp.Compile(id.Extract.Regex); err != nil {
			return fmt.Errorf("driver: %s %q record_key %q has an uncompilable regex: %v", family, fn, id.Key, err)
		}
	}
	if cat == nil {
		return nil
	}
	lane, ok := cat.LaneOf(id.Key)
	if !ok {
		return fmt.Errorf("driver: %s %q record_key key %q is not a registered property type", family, fn, id.Key)
	}
	if lane != LaneProperty {
		return fmt.Errorf("driver: %s %q record_key key %q is a %s type; a record key is a registered property type", family, fn, id.Key, lane)
	}
	if c := cat.WriterClass(id.Key); c != writerclass.Collected {
		return fmt.Errorf("driver: %s %q record_key may not be keyed by %q: %s", family, fn, id.Key, writerclass.Refusal(c, id.Key, writerclass.Outpost, ""))
	}
	return nil
}

func validateEmits(family, fn string, emits []Emit, cat Catalog) error {
	if len(emits) == 0 {
		return fmt.Errorf("driver: %s %q emits nothing", family, fn)
	}
	for _, em := range emits {
		if err := validateEmit(family, fn, em, cat); err != nil {
			return err
		}
	}
	return nil
}

// validateEmit holds one emit to its lane's shape (#1145). A log line names
// no key and reads its text through message; an event names its event type
// and carries a message and attributes; a metric or a property names its key
// and reads its value through exactly one extract. With no catalog the lane
// of a named emit is unknown, so only the shape every lane shares is held.
func validateEmit(family, fn string, em Emit, cat Catalog) error {
	lane := ""
	if em.Log != nil {
		if em.Name != "" {
			return fmt.Errorf("driver: %s %q emit %q declares log, and a log line has no catalog name; drop the name", family, fn, em.Name)
		}
		lane = LaneLog
	} else {
		if em.Name == "" {
			return fmt.Errorf("driver: %s %q emits a sample with no name (a log line declares log instead)", family, fn)
		}
		// A reserved key (a pin, the gate, a held session's account of
		// itself, a verdict or a probe timing, collection-failed, health,
		// command-issued) has one writer, never a driver's emits: emitted by
		// a driver it would land as the observed value, and for a pin the
		// worklist would deliver it back as the pin (#1035 review). The
		// writer-class ruling decides it (ADR-0161), the one the push lane
		// and the gateway read.
		// A trailing name[instance] suffix names which value of the key the
		// emit is (#1252): the catalog holds the bare name, so every check
		// below is the bare name's.
		name, _, err := SplitEmitName(em.Name)
		if err != nil {
			return fmt.Errorf("driver: %s %q emit %q %w", family, fn, em.Name, err)
		}
		if err := emittable(name); err != nil {
			return fmt.Errorf("driver: %s %q may not emit %w", family, fn, err)
		}
		if cat != nil {
			l, ok := cat.LaneOf(name)
			if !ok {
				return fmt.Errorf("driver: %s %q emits %q, which no catalog holds", family, fn, name)
			}
			if c := cat.WriterClass(name); c != writerclass.Collected {
				return fmt.Errorf("driver: %s %q may not emit %q: %s", family, fn, name, writerclass.Refusal(c, name, writerclass.Outpost, ""))
			}
			lane = l
		}
	}
	what := fmt.Sprintf("%s emit %q", fn, em.label())
	switch lane {
	case LaneLog, LaneEvent:
		if !em.Extract.empty() || em.Transform != nil {
			return fmt.Errorf("driver: %s is an event or a log line, which reads its text through message (a constant or an extract), not a top-level extract", what)
		}
	case LaneMetric, LaneProperty:
		if em.Message != nil || len(em.Attributes) > 0 {
			return fmt.Errorf("driver: %s is a %s: message and attributes ride an event or a log line", what, lane)
		}
		if err := validateExtract(fn, em); err != nil {
			return err
		}
	default:
		// No catalog: at most one extract, its regex compiling.
		if em.Extract.count() > 1 {
			return validateExtract(fn, em)
		}
		if em.Extract.Regex != "" {
			if _, err := regexp.Compile(em.Extract.Regex); err != nil {
				return fmt.Errorf("driver: %s has an uncompilable regex: %v", what, err)
			}
		}
	}
	if em.Transform != nil {
		if err := validateTransform(fn, em.Name, *em.Transform); err != nil {
			return err
		}
	}
	if em.Message != nil {
		if err := validateField(what+" message", *em.Message); err != nil {
			return err
		}
	}
	for _, k := range sortedKeys(em.Attributes) {
		if !attributeName.MatchString(k) {
			return fmt.Errorf("driver: %s attribute %q is not a name (letters, digits, - and _, at most 64)", what, k)
		}
		if err := validateField(fmt.Sprintf("%s attribute %q", what, k), em.Attributes[k]); err != nil {
			return err
		}
	}
	if em.Log != nil {
		if em.Log.Severity != nil {
			if err := validateField(what+" severity", *em.Log.Severity); err != nil {
				return err
			}
		}
		if em.Log.Facility != nil {
			if err := validateField(what+" facility", *em.Log.Facility); err != nil {
				return err
			}
		}
		if len(em.Log.Source) > 100 {
			return fmt.Errorf("driver: %s source is longer than 100 characters", what)
		}
	}
	if em.TS != nil {
		if err := validateTimeField(what, *em.TS); err != nil {
			return err
		}
	}
	if lane == LaneEvent && cat != nil {
		name, _, _ := SplitEmitName(em.Name)
		if err := checkPayloadSchema(what, em, cat.EventPayloadSchema(name)); err != nil {
			return err
		}
	}
	return nil
}

// SplitEmitName parses an emit's name (#1252, ADR-2877 point 1): a trailing
// `name[instance]` suffix names which value of the key the emit is (a fan, a
// port, a channel), the bare name the catalog key it lands under; a name with
// no bracket is the key's own value, its instance empty. The name splits on
// its last `[`, which the closing `]` must end; the bare name and the
// instance are each non-empty and hold no bracket of their own, so a nested
// or unmatched bracket is refused. The instance is held to the identity
// value's bounds (trimmed, at most MaxIdentityValue bytes, valid UTF-8, no
// control character), since it lands in a text column and an operator reads
// it. An instance may not name a transport: an
// endpoint is a value's observer, named in source, never one of its
// instances. The error reads after the emit it names. Pure.
func SplitEmitName(name string) (string, string, error) {
	open := strings.LastIndex(name, "[")
	if open < 0 {
		if strings.Contains(name, "]") {
			return "", "", fmt.Errorf("has a ] with no [: an instance suffix is name[instance], at the end of the name")
		}
		return name, "", nil
	}
	if !strings.HasSuffix(name, "]") {
		return "", "", fmt.Errorf("has a [ its name does not close with a ]: an instance suffix is name[instance], at the end of the name")
	}
	bare, instance := name[:open], name[open+1:len(name)-1]
	switch {
	case bare == "":
		return "", "", fmt.Errorf("names an instance and no key: an instance suffix is name[instance], the key before the bracket")
	case instance == "":
		return "", "", fmt.Errorf("names an empty instance: write name[instance], or the bare name for the key's own value")
	case strings.ContainsAny(bare, "[]") || strings.Contains(instance, "]"):
		return "", "", fmt.Errorf("nests or repeats its brackets: an instance suffix is one name[instance], at the end of the name")
	}
	if err := boundedText(instance); err != nil {
		return "", "", fmt.Errorf("names an instance that %w: an instance is a name a read shows and a rule matches", err)
	}
	if _, ok := transport.ByName(instance); ok {
		return "", "", fmt.Errorf("names the transport %q as its instance: an endpoint is a value's observer, its source, never one of its instances", instance)
	}
	return bare, instance, nil
}

// attributeName is the shape of an attribute's name: a JSON key an operator
// reads and a rule can name.
var attributeName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// validateField holds a constant-or-extract to exactly one of the two, the
// extract to one kind and a compiling regex, and the transform to its known
// casts.
func validateField(what string, f Field) error {
	if (f.Value != "") == (f.Extract != nil) {
		return fmt.Errorf("driver: %s declares one of value or extract", what)
	}
	if f.Extract != nil {
		if n := f.Extract.count(); n != 1 {
			return fmt.Errorf("driver: %s needs exactly one extract kind, has %d", what, n)
		}
		if f.Extract.Regex != "" {
			if _, err := regexp.Compile(f.Extract.Regex); err != nil {
				return fmt.Errorf("driver: %s has an uncompilable regex: %v", what, err)
			}
		}
	}
	if f.Transform != nil {
		if err := validateTransform(what, "", *f.Transform); err != nil {
			return err
		}
	}
	return nil
}

// validateTimeField holds a payload time to one extract, a layout the
// interpreter knows, and a zone the outpost can load.
func validateTimeField(what string, tf TimeField) error {
	if n := tf.Extract.count(); n != 1 {
		return fmt.Errorf("driver: %s ts needs exactly one extract kind, has %d", what, n)
	}
	if tf.Extract.Regex != "" {
		if _, err := regexp.Compile(tf.Extract.Regex); err != nil {
			return fmt.Errorf("driver: %s ts has an uncompilable regex: %v", what, err)
		}
	}
	if err := checkLayout(tf.Layout); err != nil {
		return fmt.Errorf("driver: %s ts %v", what, err)
	}
	if tf.Zone != "" {
		if _, err := time.LoadLocation(tf.Zone); err != nil {
			return fmt.Errorf("driver: %s ts zone %q is not a time zone the outpost knows: %v", what, tf.Zone, err)
		}
	}
	return nil
}

// checkPayloadSchema holds an event emit's attributes to its type's
// payload_schema where the schema says which fields there are: a field the
// schema closes out is refused, and so is leaving out a field it requires
// (every event would then fail the schema at ingest). The values are the
// ingest's to check.
func checkPayloadSchema(what string, em Emit, schema []byte) error {
	if len(schema) == 0 {
		return nil
	}
	var sc struct {
		Properties           map[string]json.RawMessage `json:"properties"`
		Required             []string                   `json:"required"`
		AdditionalProperties *bool                      `json:"additionalProperties"`
	}
	if err := json.Unmarshal(schema, &sc); err != nil {
		return nil // a schema of another shape: the ingest holds the values to it
	}
	if sc.AdditionalProperties != nil && !*sc.AdditionalProperties {
		for _, k := range sortedKeys(em.Attributes) {
			if _, ok := sc.Properties[k]; !ok {
				return fmt.Errorf("driver: %s attribute %q is not a field %q's payload_schema allows", what, k, em.Name)
			}
		}
	}
	for _, k := range sc.Required {
		if _, ok := em.Attributes[k]; !ok {
			return fmt.Errorf("driver: %s leaves out %q, which %q's payload_schema requires", what, k, em.Name)
		}
	}
	return nil
}

// emittable refuses a name a driver may never emit, whatever the catalog
// holds (ADR-0161): a reserved key (a native probe key, collection-failed, a
// platform key) has one writer, and it is never a driver's function. The spec
// write and the outpost's interpreter both ask, so a stored spec or a task
// derived before the refusal existed still cannot land one.
func emittable(name string) error {
	if c, ok := writerclass.Reserved(name); ok {
		return fmt.Errorf("%q: %s", name, writerclass.Refusal(c, strings.TrimSpace(name), writerclass.Push, ""))
	}
	return nil
}

// count is how many extract kinds an extract declares.
func (ex Extract) count() int {
	set := 0
	for _, v := range []string{ex.OID, ex.Regex, ex.JSONPath, ex.Key, ex.XPath} {
		if v != "" {
			set++
		}
	}
	return set
}

// empty reports an extract that declares no kind.
func (ex Extract) empty() bool { return ex.count() == 0 }

func validateExtract(fn string, em Emit) error {
	if set := em.Extract.count(); set != 1 {
		return fmt.Errorf("driver: %s emit %q needs exactly one extract kind, has %d", fn, em.Name, set)
	}
	if em.Extract.Regex != "" {
		if _, err := regexp.Compile(em.Extract.Regex); err != nil {
			return fmt.Errorf("driver: %s emit %q has an uncompilable regex: %v", fn, em.Name, err)
		}
	}
	return nil
}

func validateTransform(fn, name string, tr Transform) error {
	what := fmt.Sprintf("%s emit %q", fn, name)
	if name == "" {
		what = fn
	}
	if tr.Cast == "" && tr.Scale == 0 && len(tr.Map) == 0 {
		return fmt.Errorf("driver: %s declares an empty transform", what)
	}
	switch tr.Cast {
	case "", "int", "float", "text":
	default:
		return fmt.Errorf("driver: %s has unknown cast %q", what, tr.Cast)
	}
	return nil
}

// validateCommandTransform holds a command binding's transform to what the
// outbound side applies: a scale. The shape checks are an emit's
// (validateTransform); a cast or a map has no outbound meaning today, so it
// refuses rather than being silently ignored.
func validateCommandTransform(commandType string, tr Transform) error {
	if err := validateTransform(fmt.Sprintf("command binding %q", commandType), "", tr); err != nil {
		return err
	}
	if tr.Scale == 0 || tr.Cast != "" || len(tr.Map) > 0 {
		return fmt.Errorf("driver: command binding %q transform declares a scale alone; a command carries no cast or map", commandType)
	}
	return nil
}

// checkPollShape binds a poll's request and extractors to the transport it
// rides, so an uninterpretable combination refuses at write. snmp, udp, http,
// https and the line transports have wired poll fetchers (internal/collection);
// a poll on any other transport refuses rather than faulting every tick.
func checkPollShape(tr string, p Poll) error {
	// Every extract an emit carries is read from the one answer (#1145): its
	// value, a message, an attribute, a severity, a time.
	type located struct {
		emit string
		ex   Extract
	}
	var all []located
	for _, em := range p.Emits {
		for _, ex := range em.extracts() {
			if !ex.empty() {
				all = append(all, located{em.label(), ex})
			}
		}
	}
	// The identity is read off the same answer, held to the same binding.
	if p.RecordKey != nil {
		all = append(all, located{"record_key " + p.RecordKey.Key, p.RecordKey.Extract})
	}
	switch tr {
	case "snmp":
		if len(p.Request.Get) == 0 && p.Request.Walk == nil {
			return fmt.Errorf("driver: snmp poll %q needs a get request (the scalar OIDs to read) or a walk (a table's columns)", p.Name)
		}
		for _, em := range p.Emits {
			if (em.Log != nil || em.Extract.empty()) && em.Message == nil {
				return fmt.Errorf("driver: snmp poll %q emit %q needs a message (an oid or a value): an snmp answer has no whole text to carry", p.Name, em.label())
			}
		}
		for _, l := range all {
			if l.ex.OID == "" {
				return fmt.Errorf("driver: snmp poll %q emit %q must locate by oid", p.Name, l.emit)
			}
		}
		if err := validateWalk(p); err != nil {
			return err
		}
	case "http", "https":
		// The request is checked whole by validateHTTPRequest; here each
		// selector is bound to the response's declared format.
		for _, l := range all {
			if err := checkHTTPEmit(fmt.Sprintf("http poll %q emit %q", p.Name, l.emit), l.ex, p.Request); err != nil {
				return err
			}
		}
	case "udp":
		// A datagram carries one line (#1037): the request is a line, and an
		// answer is text a regex reads.
		if p.Request.Line == "" {
			return fmt.Errorf("driver: udp poll %q needs a line request (the datagram it sends)", p.Name)
		}
		for _, l := range all {
			if l.ex.OID != "" || l.ex.Key != "" || l.ex.JSONPath != "" || l.ex.XPath != "" {
				return fmt.Errorf("driver: udp poll %q emit %q must locate by regex (a datagram's line carries no keyed or json body)", p.Name, l.emit)
			}
		}
	case "websocket", "wss":
		// A frame is a line or a JSON document: a regex reads either, a
		// jsonpath a JSON one.
		for _, l := range all {
			if l.ex.OID != "" || l.ex.Key != "" || l.ex.XPath != "" {
				return fmt.Errorf("driver: websocket poll %q emit %q locates by jsonpath or regex (a frame carries no oid, key or markup)", p.Name, l.emit)
			}
		}
	case "tcp", "tls", "telnet", "ssh":
		if !isLineTransport(tr) {
			return fmt.Errorf("driver: poll %q rides transport %q, which has no poll fetcher yet", p.Name, tr)
		}
		if p.Request.Line == "" {
			return fmt.Errorf("driver: %s poll %q needs a line request", tr, p.Name)
		}
		for _, l := range all {
			// A line response is text: only a regex extractor can read it. An
			// extract that names an oid, key, or jsonpath (the keyed and json
			// forms) would validate clean yet fault every tick, so refuse it
			// here. An emit with no extractor at all is the general "exactly
			// one extractor" refusal's job, not this one.
			if l.ex.OID != "" || l.ex.Key != "" || l.ex.JSONPath != "" || l.ex.XPath != "" {
				return fmt.Errorf("driver: %s poll %q emit %q must locate by regex (a line response carries no keyed or json body to read an oid, key, jsonpath or xpath from)", tr, p.Name, l.emit)
			}
		}
	default:
		return fmt.Errorf("driver: poll %q rides transport %q, which has no poll fetcher (only snmp, udp, http, https and the line transports poll today)", p.Name, tr)
	}
	return nil
}

func validateMatch(what string, m Match) error {
	if m.Event != "" || m.Field != nil || m.Header != nil {
		return fmt.Errorf("driver: %s names an event, a field or a header, which only a listener's match reads; declare a prefix or a regex", what)
	}
	set := 0
	if m.Prefix != "" {
		set++
	}
	if m.Regex != "" {
		set++
		if _, err := regexp.Compile(m.Regex); err != nil {
			return fmt.Errorf("driver: %s has an uncompilable match regex: %v", what, err)
		}
	}
	if set != 1 {
		return fmt.Errorf("driver: %s needs exactly one match rule, has %d", what, set)
	}
	return nil
}
