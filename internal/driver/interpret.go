package driver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	// The zone database rides the binary, so a payload time read in a
	// declared zone parses on an outpost whose image carries none.
	_ "time/tzdata"

	"github.com/hyperscaleav/omniglass/internal/logline"
	"github.com/hyperscaleav/omniglass/internal/transport"
)

// The compiled runtime unit and its interpreter (#814). Attach bakes each spec
// function into a task spec (internal/storage); the outpost parses that spec back
// into a BakedFunction and interprets fetched payloads against it: locate each
// emit, apply its declared transform, type it by its baked lane. Interpretation
// is pure (payload in, samples and faults out); fetching lives with the
// transport clients in internal/collection.

// BakedEmit is one emit with its lane resolved at attach: the compile step,
// so interpretation never consults a catalog. A log line's lane is "log" and
// it has no name. The fields beside the extract (#1145) are omitted when
// unset, so a spec that declares none bakes to the bytes it always did and
// its task keeps its content hash. Name is the catalog key, the bare name of
// an emit authored `name[instance]` (#1252), and Instance its suffix, empty
// for the key's own value.
type BakedEmit struct {
	Name       string           `json:"name,omitempty"`
	Instance   string           `json:"instance,omitempty"`
	Lane       string           `json:"lane"`
	Extract    Extract          `json:"extract,omitzero"`
	Transform  *Transform       `json:"transform,omitempty"`
	Message    *Field           `json:"message,omitempty"`
	Attributes map[string]Field `json:"attributes,omitempty"`
	Log        *LogEmit         `json:"log,omitempty"`
	TS         *TimeField       `json:"ts,omitempty"`
}

// BakedFunction is one derived task's spec: the driver function carried whole.
// Schedule and Request ride poll tasks; Arm and Match ride listen tasks.
type BakedFunction struct {
	Driver   string      `json:"driver"`
	Version  string      `json:"version,omitempty"`
	Function string      `json:"function"`
	Schedule *Schedule   `json:"schedule,omitempty"`
	Request  *Request    `json:"request,omitempty"`
	Arm      []string    `json:"arm,omitempty"`
	Match    *Match      `json:"match,omitempty"`
	Emits    []BakedEmit `json:"emits"`
	// Records and Identity are the function's (#1386), omitted when unset so
	// a function declaring neither bakes to the bytes it always did and its
	// task keeps its content hash.
	// RecordKey keeps its wire word "identity" in a baked task: the task is
	// the server's own note to an outpost, not the driver spec, and its word
	// is part of the task's content hash.
	Records   string         `json:"records,omitempty"`
	RecordKey *RecordKeySpec `json:"identity,omitempty"`
	// ListsRecords makes a complete read of this poll say which records it
	// listed (#3633). Omitted when unset, so a poll that does not list keeps
	// its task hash.
	ListsRecords bool `json:"lists_records,omitempty"`
	// Instance is a table poll's row name (#2886), omitted when unset.
	Instance *Extract `json:"instance,omitempty"`
	// Unmatched rides listen tasks: the spec's unmatched-line policy (#817).
	Unmatched string `json:"unmatched,omitempty"`
	// Log rides a push transport's listen tasks: whether a claimed message
	// also lands its raw log line (#1024, decision 5); nil is true.
	Log *bool `json:"log,omitempty"`
}

// ParseBaked decodes a derived task's spec. Strict like Parse: the writer is
// the attach path, so an unknown field here is corruption, not authoring.
func ParseBaked(raw []byte) (*BakedFunction, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var fn BakedFunction
	if err := dec.Decode(&fn); err != nil {
		return nil, fmt.Errorf("driver: parse baked function: %w", err)
	}
	return &fn, nil
}

// IsBaked reports whether a task spec is a baked driver function, which is
// what tells a driver task from the reachability probe's bare "{}" spec.
func IsBaked(raw []byte) bool {
	var probe struct {
		Driver string `json:"driver"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return false
	}
	return probe.Driver != ""
}

// Payload is one fetched response in the forms extractors read: Values for
// keyed lookups (OID to value for SNMP, key to value for a key-value body),
// Text for regex capture, JSON for path extraction, and Body in its declared
// Format (with the Namespaces its xpaths bind) for an xpath over an xml or
// html answer (#902). A fetcher fills the forms its transport produces and
// leaves the rest zero.
type Payload struct {
	Values map[string]string
	// Walked is an snmp walk's answer (#2853), nil when the poll walks
	// nothing or its walk could not be read. Over a walk poll, Values is the
	// get's answer, nil when the get could not be read: the two are two
	// reads, and a read the fetch could not make lands nothing.
	Walked     *Walked
	Text       string
	JSON       []byte
	Body       []byte
	Format     string
	Namespaces map[string]string
	// docs caches the parsed documents, so a payload is parsed once however
	// many emits read it.
	docs *parsedDocs
}

// HTTPPayload is an http answer's body in every form its request's format
// admits: always the text a regex reads, the JSON a jsonpath reads when the
// format is json, and the body an xpath reads when it is xml or html.
func HTTPPayload(body []byte, req *Request) Payload {
	p := Payload{Text: string(body), Body: body, Format: FormatJSON}
	if req != nil {
		p.Format, p.Namespaces = req.FormatOf(), req.Namespaces
	}
	if p.Format == FormatJSON {
		p.JSON = body
	}
	return p
}

// Emitted is one interpreted emit: its catalog name (none for a log line),
// its baked lane, and the typed value (Value on the metric lane, Text
// elsewhere: a property's value, an event's or a log line's message). An
// event's payload and a log line's attributes ride Attributes as a JSON
// object; a log line's severity (canonical), facility and source beside
// them. Clamped marks a payload time ahead of arrival past the window,
// landed at arrival instead.
type Emitted struct {
	Name string
	// Instance is the emit's authored instance (#1252), which the outpost
	// carries on the wire; empty for the key's own value and a log line.
	Instance   string
	Lane       string
	Value      float64
	Text       string
	IsText     bool
	TS         time.Time
	Attributes json.RawMessage
	Severity   string
	Facility   string
	Source     string
	Clamped    bool
	// Emit is the emit's index in its function, which tells apart two emits
	// that share a name (two log lines, two of one event type) wherever an
	// emit is remembered (a plain poll's change memory).
	Emit int
	// Record is the record's index in its function's records (#1386), zero
	// when the function reads none; Identity is the identity the record
	// read, nil on a function declaring none and on a line of a record whose
	// identity did not resolve (#3739).
	Record   int
	Identity *Identity
	// Rows is a table read's (LaneTable, #2886): the instance of every row
	// a complete read of the table saw, in its order. An empty table is a
	// read of no rows; a failed or capped read yields no table read at all.
	Rows []string
}

// ClampWindow is how far ahead of its arrival a payload's time may claim to
// be before it lands at arrival instead (#1145 decision 3): the outpost-probe
// cap's figure (ADR-0161 point 7).
const ClampWindow = 5 * time.Minute

// Interpret locates and transforms every emit against one payload. Emits that
// resolve land in the returned samples; each one that does not is a fault
// naming the emit, so the caller lands a collection-failed event rather than
// silently dropping it or shipping a wrong-lane sample. The two lists are
// independent: a payload missing one emit still lands the rest.
func (fn *BakedFunction) Interpret(p Payload, ts time.Time) ([]Emitted, []error) {
	prefix := fmt.Sprintf("driver: %s/%s", fn.Driver, fn.Function)
	if fn.Walks() {
		return fn.interpretWalk(prefix, p, ts)
	}
	if fn.Records == "" {
		out, rf := fn.interpretRecord(p, ts, 0, nil)
		var faults []error
		if rf.identity != nil {
			faults = append(faults, fmt.Errorf("%s record_key %q: %w; the record lands nothing", prefix, fn.RecordKey.Key, rf.identity))
		}
		for _, ef := range rf.emits {
			faults = append(faults, fmt.Errorf("%s emit %q: %w", prefix, fn.Emits[ef.emit].label(), ef.err))
		}
		return out, faults
	}
	records, err := recordsOf(p.JSON, fn.Records)
	if err != nil {
		return nil, []error{fmt.Errorf("%s records %q: %w; nothing landed", prefix, fn.Records, err)}
	}
	var capped error
	limit := MaxRecords
	if fn.Request != nil && fn.Request.Paginate != nil {
		// A paged walk was bounded by its own rule (Pagination.Walk).
		limit = max(limit, fn.Request.Paginate.RecordsCap())
	}
	if len(records) > limit {
		capped = fmt.Errorf("%s records %q hold %d records, past the cap of %d: the first %d were read and the last %d not read", prefix, fn.Records, len(records), limit, limit, len(records)-limit)
		records = records[:limit]
	}
	payloads := make([]Payload, len(records))
	for i, rec := range records {
		payloads[i] = recordPayload(rec)
	}
	out, rt := fn.interpretRows(payloads, ts, nil)
	// One fault per kind per run, however many records share it: ten
	// thousand records with a renamed id field are one fault, not a flood
	// of collection-failed events or one unbounded raw-line attribute.
	var faults []error
	if fn.IsTable() {
		labels := make([]rowLabel, len(records))
		for i := range records {
			labels[i].index = strconv.Itoa(i)
			if fn.Instance != nil {
				labels[i].name, labels[i].err = rowName(*fn.Instance, payloads[i])
				labels[i].declared = true
			}
		}
		out, faults = fn.tableRead(prefix, "records", out, labels, capped == nil, ts)
	}
	if fn.ListsRecords && fn.RecordKey != nil {
		out = fn.recordRead(out, payloads, rt, capped == nil, ts)
	}
	if fn.IsIdentifiedTable() {
		var named []error
		out, named = fn.identifiedRows(prefix, out, payloads)
		faults = append(faults, named...)
	}
	faults = append(faults, rt.faults(prefix, fn, len(records), "records")...)
	if capped != nil {
		faults = append(faults, capped)
	}
	return out, faults
}

// rowTally is what a run of records did not yield, one tally per kind: the
// records whose identity missed, and each emit's faults by emit index.
type rowTally struct {
	missed faultTally
	emits  map[int]*faultTally
}

// interpretRows reads each payload as one record of the function (a JSON
// record, a walk's row), skipping the emits skip names, and tallies what
// each did not yield.
func (fn *BakedFunction) interpretRows(rows []Payload, ts time.Time, skip func(BakedEmit) bool) ([]Emitted, rowTally) {
	var out []Emitted
	rt := rowTally{emits: map[int]*faultTally{}}
	for i, row := range rows {
		e, rf := fn.interpretRecord(row, ts, i, skip)
		out = append(out, e...)
		if rf.identity != nil {
			rt.missed.add(i, rf.identity)
		}
		for _, ef := range rf.emits {
			if rt.emits[ef.emit] == nil {
				rt.emits[ef.emit] = &faultTally{}
			}
			rt.emits[ef.emit].add(i, ef.err)
		}
	}
	return out, rt
}

// faults renders the tally, one fault per kind across n records (noun names
// them: records, or a walk's rows).
func (rt rowTally) faults(prefix string, fn *BakedFunction, n int, noun string) []error {
	var faults []error
	if rt.missed.count > 0 {
		faults = append(faults, fmt.Errorf("%s record_key %q missed on %d of %d %s (%s): %w; those records land nothing", prefix, fn.RecordKey.Key, rt.missed.count, n, noun, rt.missed.which(noun), rt.missed.first))
	}
	for i, em := range fn.Emits {
		if t := rt.emits[i]; t != nil {
			faults = append(faults, fmt.Errorf("%s emit %q faulted on %d of %d %s (%s): %w", prefix, em.label(), t.count, n, noun, t.which(noun), t.first))
		}
	}
	return faults
}

// tableRead names a table read's rows (rowNames) and stamps each row's emits
// with its row's instance; a complete read (ADR-2877 point 4: reached its
// rows, not capped) also says which rows it saw, on the table lane. The
// faults are the naming's: the rows a declared name did not name, and the
// names more than one row shared. noun names the rows (records, rows).
func (fn *BakedFunction) tableRead(prefix, noun string, out []Emitted, labels []rowLabel, complete bool, ts time.Time) ([]Emitted, []error) {
	names, unnamed, dups := rowNames(labels)
	for i := range out {
		if out[i].Lane != LaneLog {
			out[i].Instance = names[out[i].Record]
		}
	}
	var faults []error
	if unnamed.count > 0 {
		faults = append(faults, fmt.Errorf("%s instance %q named no row on %d of %d %s (%s): %w; those rows land at their index", prefix, fn.Instance.selector(), unnamed.count, len(labels), noun, unnamed.which(noun), unnamed.first))
	}
	if dups != "" {
		faults = append(faults, fmt.Errorf("%s instance %q names more than one row: %s", prefix, fn.Instance.selector(), dups))
	}
	if complete {
		out = append(out, Emitted{Lane: LaneTable, TS: ts, Rows: names})
	}
	return out, faults
}

// IsIdentifiedTable reports whether the function reads an identified table
// (ADR-2865, amending ADR-2877 point 11): records with an identity and an
// instance, each record a row of the table of the owner its identity names.
func (fn *BakedFunction) IsIdentifiedTable() bool {
	return fn.Records != "" && fn.RecordKey != nil && fn.Instance != nil
}

// identifiedRows names an identified table's rows and stamps each record's
// samples with its row's instance. Rows are named within their owner (two
// rooms may each hold a camera of one name), a name shared within one owner
// landing as `<name>#<index>` with a fault, a name the record lacks at its
// index with a fault, the index the row's position among its owner's rows. No table lane is emitted: the complete read's account
// of rows is kept for a table on the poll's own component, and an identified
// table's rows are not tracked missing or ended.
func (fn *BakedFunction) identifiedRows(prefix string, out []Emitted, payloads []Payload) ([]Emitted, []error) {
	owners := map[string][]int{}
	var order []string
	for i, p := range payloads {
		v, err := identityValue(fn.RecordKey.Key, fn.RecordKey.Extract, p)
		if err != nil {
			continue // the record landed nothing; its miss is already a fault
		}
		if _, seen := owners[v]; !seen {
			order = append(order, v)
		}
		owners[v] = append(owners[v], i)
	}
	names := make([]string, len(payloads))
	var unnamed faultTally
	var dups []string
	for _, owner := range order {
		idx := owners[owner]
		labels := make([]rowLabel, len(idx))
		for j, i := range idx {
			// Indexed within the owner, so a row's fallback name holds
			// while another owner's rows come and go.
			labels[j].index = strconv.Itoa(j)
			labels[j].name, labels[j].err = rowName(*fn.Instance, payloads[i])
			labels[j].declared = true
		}
		got, _, d := rowNames(labels)
		for j, i := range idx {
			names[i] = got[j]
			if labels[j].err != nil {
				unnamed.add(i, labels[j].err)
			}
		}
		if d != "" {
			dups = append(dups, owner+": "+d)
		}
	}
	for i := range out {
		if out[i].Lane != LaneLog && out[i].Identity != nil {
			out[i].Instance = names[out[i].Record]
		}
	}
	var faults []error
	if unnamed.count > 0 {
		faults = append(faults, fmt.Errorf("%s instance %q named no row on %d of %d records (%s): %w; those rows land at their index", prefix, fn.Instance.selector(), unnamed.count, len(payloads), unnamed.which("records"), unnamed.first))
	}
	if len(dups) > 0 {
		faults = append(faults, fmt.Errorf("%s instance %q names more than one row of one owner: %s", prefix, fn.Instance.selector(), strings.Join(dups, "; ")))
	}
	return out, faults
}

// MaxRecords bounds the records one payload yields for one function: a
// record multiplies every emit, so past it the rest are not read and one
// fault says how many.
const MaxRecords = 2048

// IsTable reports whether the function reads a table (#2886, ADR-2877
// point 3): records with no identity and a sample emit, each record a row on
// the function's own component. Records with only log emits name no row.
func (fn *BakedFunction) IsTable() bool {
	if fn.Records == "" || fn.RecordKey != nil {
		return false
	}
	return slices.ContainsFunc(fn.Emits, func(em BakedEmit) bool { return em.Lane != LaneLog })
}

// rowLabel is one row of a table read as its namer sees it: its index (a
// JSON record's position in the read, a walk row's OID index), and, when the
// table declares a name column, the name read off the row or why none was.
type rowLabel struct {
	index    string
	declared bool
	name     string
	err      error
}

// rowNames names every row of a table read (ADR-2877 points 3 and 8): the
// declared name column's value, held to an identity value's bounds and
// naming no transport (an endpoint is an observer, never a row), else the
// row's index; a declared column that names no row (missing, empty, out of
// bounds) falls back to the index and is tallied in unnamed. Two rows
// sharing a name land as `<name>#<index>`, deterministic while the collision
// lasts, and dups names each such name and where its rows landed; a renamed
// row meeting a row already so named is renamed again, so the read's names
// are distinct. One namer for every table, a JSON records poll's and an snmp
// walk's alike. Pure.
func rowNames(labels []rowLabel) (names []string, unnamed faultTally, dups string) {
	names = make([]string, len(labels))
	for i, l := range labels {
		names[i] = l.index
		if !l.declared {
			continue
		}
		if l.err != nil {
			unnamed.add(i, l.err)
			continue
		}
		names[i] = l.name
	}
	var said []string
	for pass := 0; pass <= len(names); pass++ {
		at := map[string][]int{}
		for i, n := range names {
			at[n] = append(at[n], i)
		}
		var shared []string
		for n, rows := range at {
			if len(rows) > 1 {
				shared = append(shared, n)
			}
		}
		if len(shared) == 0 {
			break
		}
		slices.Sort(shared)
		for _, n := range shared {
			landed := make([]string, 0, len(at[n]))
			for _, i := range at[n] {
				names[i] = suffixed(n, labels[i].index)
				landed = append(landed, names[i])
			}
			if len(said) < faultRecordsShown {
				said = append(said, fmt.Sprintf("%q on %d rows, landed as %s", n, len(at[n]), strings.Join(landed, ", ")))
			}
		}
	}
	return names, unnamed, strings.Join(said, "; ")
}

// suffixed is a duplicate row's `<name>#<index>`, its name cut on a rune
// boundary (and trimmed) when the whole would pass an instance's bound, so a
// long shared name still lands as an instance the server takes. Pure.
func suffixed(name, index string) string {
	tail := "#" + index
	if len(name)+len(tail) > MaxIdentityValue {
		cut := max(MaxIdentityValue-len(tail), 0)
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = strings.TrimSpace(name[:cut])
	}
	return name + tail
}

// rowName reads one row's declared name: located as an identity value is (a
// JSON number as its literal; a walk row's cell by its column), trimmed,
// bounded, and naming no transport.
func rowName(ex Extract, p Payload) (string, error) {
	var raw string
	var err error
	if ex.JSONPath != "" {
		raw, err = jsonLiteral(p.JSON, ex.JSONPath)
	} else {
		raw, err = locate(ex, p)
	}
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(raw)
	if err := boundedText(v); err != nil {
		return "", fmt.Errorf("the name %w", err)
	}
	if _, ok := transport.ByName(v); ok {
		return "", fmt.Errorf("the name %q is a transport's: an endpoint is a value's observer, never a row", v)
	}
	return v, nil
}

// selector names the extract in a fault: its jsonpath or its oid.
func (ex *Extract) selector() string {
	if ex == nil {
		return ""
	}
	if ex.JSONPath != "" {
		return ex.JSONPath
	}
	return ex.OID
}

// faultRecordsShown is how many record numbers a collapsed fault lists.
const faultRecordsShown = 10

// faultTally is one kind of fault across a payload's records: how many
// records met it, the first few (1-based), and the first error, which
// stands for the rest.
type faultTally struct {
	count int
	shown []int
	first error
}

func (t *faultTally) add(record int, err error) {
	if t.count == 0 {
		t.first = err
	}
	t.count++
	if len(t.shown) < faultRecordsShown {
		t.shown = append(t.shown, record+1)
	}
}

// which names the records (or rows: noun) a fault met: the first few, and
// how many more.
func (t *faultTally) which(noun string) string {
	parts := make([]string, len(t.shown))
	for i, n := range t.shown {
		parts[i] = strconv.Itoa(n)
	}
	s := noun + " " + strings.Join(parts, ", ")
	if more := t.count - len(t.shown); more > 0 {
		s += fmt.Sprintf(", and %d more", more)
	}
	return s
}

// recordFaults is what one record did not yield: its identity's fault (the
// record then landed nothing but its log lines), and each emit's.
type recordFaults struct {
	identity error
	emits    []emitFault
}

type emitFault struct {
	emit int
	err  error
}

// interpretRecord reads one record (the whole payload when the function
// declares no records): its identity, then every emit skip does not name (a
// walk reads its get's emits and its rows' apart). A record whose identity
// does not resolve lands nothing but its log lines, which then carry no
// identity and stay on the managing component (#3739).
func (fn *BakedFunction) interpretRecord(p Payload, ts time.Time, record int, skip func(BakedEmit) bool) ([]Emitted, recordFaults) {
	if p.docs == nil {
		p.docs = &parsedDocs{}
	}
	var out []Emitted
	var rf recordFaults
	var id *Identity
	if fn.RecordKey != nil {
		v, err := identityValue(fn.RecordKey.Key, fn.RecordKey.Extract, p)
		if err != nil {
			rf.identity = err
		} else {
			id = &Identity{Key: fn.RecordKey.Key, Value: v}
		}
	}
	for i, em := range fn.Emits {
		if rf.identity != nil && em.Lane != LaneLog {
			continue
		}
		if skip != nil && skip(em) {
			continue
		}
		e, landed, err := interpretEmit(em, p, ts)
		if err != nil {
			rf.emits = append(rf.emits, emitFault{emit: i, err: err})
		}
		if landed {
			e.Emit, e.Record = i, record
			if em.Lane != LaneLog {
				e.Instance = em.Instance
			}
			// A log line names its record too (#3739): the server places it
			// on what the record is about. Its instance stays its own: the
			// record's table row names no line.
			e.Identity = id
			out = append(out, e)
		}
	}
	return out, rf
}

// MaxIdentityValue bounds an identity's key and value: a match key's value
// an operator binds and reads, not a payload.
const MaxIdentityValue = 256

// ValidIdentity holds an identity to its bounds: a key and a value each
// non-empty, already trimmed, at most MaxIdentityValue bytes, valid UTF-8
// and free of control characters. The engine reads every identity through
// it, and a server that receives one off the wire can hold it to the same.
func ValidIdentity(id Identity) error {
	if err := boundedText(id.Key); err != nil {
		return fmt.Errorf("the key %w", err)
	}
	if err := boundedText(id.Value); err != nil {
		return fmt.Errorf("the value %w", err)
	}
	return nil
}

func boundedText(v string) error {
	switch {
	case v == "":
		return fmt.Errorf("is empty")
	case strings.TrimSpace(v) != v:
		return fmt.Errorf("carries leading or trailing space")
	case len(v) > MaxIdentityValue:
		return fmt.Errorf("is %d bytes, longer than %d", len(v), MaxIdentityValue)
	case !utf8.ValidString(v):
		return fmt.Errorf("is not valid UTF-8")
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("carries a control character")
		}
	}
	return nil
}

// recordRead says which records a poll that lists a service's records saw
// (#3633): one record-read emit naming the key and the value of every record.
// It is added only for a complete read: every record named, none left unread
// by the cap. A record whose key could not be read leaves the read out, since
// the read cannot say which record that was. An empty list is a complete read
// of no records. Pure.
func (fn *BakedFunction) recordRead(out []Emitted, payloads []Payload, rt rowTally, uncapped bool, ts time.Time) []Emitted {
	if !uncapped || rt.missed.count > 0 {
		return out
	}
	seen := make(map[string]bool, len(payloads))
	values := make([]string, 0, len(payloads))
	for _, p := range payloads {
		v, err := identityValue(fn.RecordKey.Key, fn.RecordKey.Extract, p)
		if err != nil {
			return out
		}
		if !seen[v] {
			seen[v] = true
			values = append(values, v)
		}
	}
	return append(out, Emitted{Lane: LaneRecordRead, Name: fn.RecordKey.Key, TS: ts, Rows: values})
}

// identityValue reads a record's identity value: located like an emit's
// value (a JSON number as its literal, so two ids past 2^53 stay two),
// trimmed, and held to ValidIdentity.
func identityValue(key string, ex Extract, p Payload) (string, error) {
	var raw string
	var err error
	if ex.JSONPath != "" {
		raw, err = jsonLiteral(p.JSON, ex.JSONPath)
	} else {
		raw, err = locate(ex, p)
	}
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(raw)
	if err := ValidIdentity(Identity{Key: key, Value: v}); err != nil {
		return "", err
	}
	return v, nil
}

// recordsOf walks a dotted path (the jsonpath grammar) into a JSON document
// and returns the array it lands on, each element as its own compact JSON. A
// path that misses or lands on anything but an array is an error; an empty
// array is no records, and no error.
func recordsOf(doc []byte, path string) ([][]byte, error) {
	if len(doc) == 0 {
		return nil, fmt.Errorf("the response carries no JSON body")
	}
	cur := json.RawMessage(doc)
	for _, step := range strings.Split(path, ".") {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(cur, &obj); err != nil || obj == nil {
			if !json.Valid(cur) {
				return nil, fmt.Errorf("the response is not JSON")
			}
			return nil, fmt.Errorf("the path steps through a non-object")
		}
		next, ok := obj[step]
		if !ok {
			return nil, fmt.Errorf("the response has no key %q", step)
		}
		cur = next
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(cur, &elems); err != nil || elems == nil {
		return nil, fmt.Errorf("the path lands on a non-array")
	}
	out := make([][]byte, 0, len(elems))
	for _, el := range elems {
		var buf bytes.Buffer
		if err := json.Compact(&buf, el); err != nil {
			return nil, fmt.Errorf("a record is not JSON: %v", err)
		}
		out = append(out, buf.Bytes())
	}
	return out, nil
}

// recordPayload is one record as its own payload: its compact JSON is both
// the JSON a jsonpath reads and the text a regex reads.
func recordPayload(rec []byte) Payload {
	return Payload{JSON: rec, Text: string(rec), Body: rec, Format: FormatJSON}
}

// extracts is every extract a baked emit carries (its value, a message, an
// attribute, a severity, a time), as Emit.extracts is an authored one's.
func (em BakedEmit) extracts() []Extract {
	return Emit{Extract: em.Extract, Message: em.Message, Attributes: em.Attributes, Log: em.Log, TS: em.TS}.extracts()
}

// label names a baked emit in a fault: its key, or "log" for a log line.
func (em BakedEmit) label() string {
	if em.Lane == LaneLog && em.Name == "" {
		return "log"
	}
	if em.Instance != "" {
		return em.Name + "[" + em.Instance + "]"
	}
	return em.Name
}

// interpretEmit reads one emit off a payload. landed reports an emit that
// lands; err is a fault, which may come with a landed emit (a payload time
// that does not parse lands the record at arrival and says so).
func interpretEmit(em BakedEmit, p Payload, arrival time.Time) (Emitted, bool, error) {
	if em.Lane != LaneLog {
		if err := emittable(em.Name); err != nil {
			return Emitted{}, false, err
		}
	}
	ts, claimed, tsErr := emitTime(em.TS, p, arrival)
	clamped := claimed != ""
	if em.Lane == LaneEvent {
		e, err := interpretEvent(em, p)
		if err != nil {
			return Emitted{}, false, err
		}
		e.TS, e.Clamped = ts, clamped
		return e, true, tsErr
	}
	if em.Lane == LaneLog {
		e, missed := interpretLogLine(em, p)
		e.TS, e.Clamped = ts, clamped
		if clamped {
			e.Attributes = mergeAttributes(e.Attributes, map[string]any{"ts_claimed": claimed})
		}
		e.Text, e.Attributes = logline.Cap(e.Text, e.Attributes)
		if tsErr != nil {
			missed = append(missed, tsErr.Error())
		}
		if len(missed) > 0 {
			return e, true, fmt.Errorf("the line landed with %s", strings.Join(missed, "; "))
		}
		return e, true, nil
	}
	e, err := interpretSample(em, p)
	if err != nil {
		return Emitted{}, false, err
	}
	e.TS, e.Clamped = ts, clamped
	return e, true, tsErr
}

// interpretSample reads a metric or a property: locate, transform, type.
func interpretSample(em BakedEmit, p Payload) (Emitted, error) {
	raw, err := locate(em.Extract, p)
	if err != nil {
		return Emitted{}, err
	}
	if em.Transform != nil && len(em.Transform.Map) > 0 {
		mapped, ok := em.Transform.Map[raw]
		if !ok {
			return Emitted{}, fmt.Errorf("value %q has no entry in the declared map", raw)
		}
		raw = mapped
	}

	e := Emitted{Name: em.Name, Lane: em.Lane}
	if em.Lane == LaneMetric {
		v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return Emitted{}, fmt.Errorf("value %q is not numeric, and the metric lane carries numbers", raw)
		}
		if em.Transform != nil && em.Transform.Scale != 0 {
			v = scaled(v, em.Transform.Scale)
		}
		if em.Transform != nil && em.Transform.Cast == "int" {
			v = math.Trunc(v)
		}
		e.Value = v
		return e, nil
	}

	// Every other lane carries the value as text. A scale on a text lane
	// still means "this is numeric": parse, scale, and render it back.
	text, err := numericText(raw, em.Transform)
	if err != nil {
		return Emitted{}, err
	}
	e.Text, e.IsText = text, true
	return e, nil
}

// scaled is v times a declared scale, held to 15 significant digits: a float
// product carries noise past that (41 * 0.01 is 0.41000000000000003), and a
// percentage read as a ratio must equal the ratio an operator intended, so the
// observed and intended values compare equal. Pure.
func scaled(v, scale float64) float64 {
	out, err := strconv.ParseFloat(strconv.FormatFloat(v*scale, 'g', 15, 64), 64)
	if err != nil {
		return v * scale
	}
	return out
}

// numericText applies a text lane's scale and int cast to a raw value (the
// map has already run): a scale or an int cast means the value is numeric,
// so it is parsed, shaped, and rendered back.
func numericText(raw string, tr *Transform) (string, error) {
	if tr != nil && tr.Scale != 0 {
		v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return "", fmt.Errorf("value %q is not numeric, and the transform declares a scale", raw)
		}
		raw = strconv.FormatFloat(scaled(v, tr.Scale), 'f', -1, 64)
	}
	if tr != nil && tr.Cast == "int" {
		v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return "", fmt.Errorf("value %q is not numeric, and the transform declares an int cast", raw)
		}
		raw = strconv.FormatInt(int64(math.Trunc(v)), 10)
	}
	return raw, nil
}

// interpretEvent reads an event (#1145): its message (a constant or an
// extract, by default the whole payload text) and its attributes, rendered
// into its payload. An event is a semantic assertion, so a field that does
// not locate lands nothing, as a metric that does not locate lands nothing.
func interpretEvent(em BakedEmit, p Payload) (Emitted, error) {
	e := Emitted{Name: em.Name, Lane: em.Lane, IsText: true, Text: logline.Clean(p.Text)}
	if em.Message != nil {
		text, _, err := em.Message.resolve(p)
		if err != nil {
			return Emitted{}, fmt.Errorf("message: %w", err)
		}
		e.Text = text
	}
	attrs := map[string]any{}
	for _, k := range sortedKeys(em.Attributes) {
		_, typed, err := em.Attributes[k].resolve(p)
		if err != nil {
			return Emitted{}, fmt.Errorf("attribute %q: %w", k, err)
		}
		attrs[k] = typed
	}
	if len(attrs) > 0 {
		b, err := json.Marshal(attrs)
		if err != nil {
			return Emitted{}, fmt.Errorf("attributes: %w", err)
		}
		e.Attributes = b
	}
	if e.Text == "" && len(attrs) == 0 {
		return Emitted{}, fmt.Errorf("the event carries no message and no attributes, so it says nothing")
	}
	return e, nil
}

// interpretLogLine reads a log line (#1145): its message, attributes,
// severity, facility and source. A log line is raw arrival, so it always
// lands: a message extract that misses falls back to the whole payload text,
// and a severity, facility or attribute that misses is left out. missed
// names every field that did, which the caller reports as a fault.
func interpretLogLine(em BakedEmit, p Payload) (Emitted, []string) {
	e := Emitted{Lane: LaneLog, IsText: true, Text: logline.Clean(p.Text)}
	var missed []string
	if em.Message != nil {
		if text, _, err := em.Message.resolve(p); err != nil {
			missed = append(missed, "its whole text, its message missing: "+err.Error())
		} else {
			e.Text = text
		}
	}
	attrs := map[string]any{}
	for _, k := range sortedKeys(em.Attributes) {
		_, typed, err := em.Attributes[k].resolve(p)
		if err != nil {
			missed = append(missed, fmt.Sprintf("no attribute %q: %v", k, err))
			continue
		}
		attrs[k] = typed
	}
	if len(attrs) > 0 {
		if b, err := json.Marshal(attrs); err != nil {
			missed = append(missed, "no attributes: "+err.Error())
		} else {
			e.Attributes = b
		}
	}
	if em.Log != nil {
		if em.Log.Severity != nil {
			if word, _, err := em.Log.Severity.resolve(p); err != nil {
				missed = append(missed, "no severity: "+err.Error())
			} else {
				e.Severity, e.Attributes = logline.Normalize(word, e.Attributes)
			}
		}
		if em.Log.Facility != nil {
			if fac, _, err := em.Log.Facility.resolve(p); err != nil {
				missed = append(missed, "no facility: "+err.Error())
			} else {
				e.Facility = fac
			}
		}
		e.Source = em.Log.Source
	}
	return e, missed
}

// resolve reads a field: its constant, or its extract located in the
// payload, shaped by its transform (the map, then the scale and int cast a
// text lane applies). typed is the value as a payload carries it: a JSON
// number for a cast to int or float, a string otherwise.
func (f Field) resolve(p Payload) (string, any, error) {
	raw := f.Value
	if f.Extract != nil {
		v, err := locate(*f.Extract, p)
		if err != nil {
			return "", nil, err
		}
		raw = v
	}
	tr := f.Transform
	if tr != nil && len(tr.Map) > 0 {
		mapped, ok := tr.Map[raw]
		if !ok {
			return "", nil, fmt.Errorf("value %q has no entry in the declared map", raw)
		}
		raw = mapped
	}
	text, err := numericText(raw, tr)
	if err != nil {
		return "", nil, err
	}
	text = logline.Clean(text)
	if tr != nil && (tr.Cast == "int" || tr.Cast == "float") {
		v, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if err != nil {
			return "", nil, fmt.Errorf("value %q is not numeric, and the transform declares a %s cast", text, tr.Cast)
		}
		// NaN and Inf parse without error, and no JSON can carry them (a
		// payload refuses to encode), so a non-finite value is a fault, as a
		// calc rule's non-finite output is.
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return "", nil, fmt.Errorf("value %q is not a finite number", text)
		}
		return text, v, nil
	}
	return text, text, nil
}

// emitTime is an emit's time: arrival when it declares none, else the
// payload's time in its layout. claimed is set (the time as the payload
// stated it) when that time is past ClampWindow ahead of arrival, which
// lands the record at arrival instead. A time that does not parse lands the
// record at arrival and is a fault naming the layout.
func emitTime(tf *TimeField, p Payload, arrival time.Time) (ts time.Time, claimed string, err error) {
	if tf == nil {
		return arrival, "", nil
	}
	raw, err := locate(tf.Extract, p)
	if err != nil {
		return arrival, "", fmt.Errorf("ts: %w", err)
	}
	t, err := parseTime(strings.TrimSpace(raw), tf.Layout, tf.Zone, arrival)
	if err != nil {
		return arrival, "", fmt.Errorf("ts %q does not parse as %s: %w", raw, tf.Layout, err)
	}
	if t.After(arrival.Add(ClampWindow)) {
		return arrival, t.UTC().Format(time.RFC3339Nano), nil
	}
	return t.UTC(), "", nil
}

// The payload time layouts.
const (
	LayoutRFC3339 = "rfc3339"
	LayoutRFC3164 = "rfc3164"
	LayoutUnix    = "unix"
	LayoutUnixMS  = "unix-ms"
	layoutGo      = "go:"
)

// checkLayout refuses a layout the interpreter cannot read: one of the named
// layouts, or go: and a Go reference layout that reads back what it writes.
func checkLayout(layout string) error {
	switch layout {
	case LayoutRFC3339, LayoutRFC3164, LayoutUnix, LayoutUnixMS:
		return nil
	}
	l, ok := strings.CutPrefix(layout, layoutGo)
	if !ok || l == "" {
		return fmt.Errorf("layout %q is not one of rfc3339, rfc3164, unix, unix-ms or go:<a Go reference layout>", layout)
	}
	ref := time.Date(2006, 1, 2, 15, 4, 5, 0, time.UTC)
	back, err := time.Parse(l, ref.Format(l))
	if err != nil {
		return fmt.Errorf("layout %q does not read back what it writes: %v", layout, err)
	}
	// A layout without a date would land every line on 1 January: it must
	// carry a month and a day (a year left out is the one nearest arrival).
	if back.Month() != ref.Month() || back.Day() != ref.Day() {
		return fmt.Errorf("layout %q carries no month and a day, so every line would land on 1 January; give it a month and a day", layout)
	}
	return nil
}

// parseTime reads raw in a layout. A time with no year (rfc3164, or a Go
// layout without one) takes the year that puts it nearest arrival, so a
// line from 31 December read on 1 January lands in the year it was written;
// a time with no zone is read in zone (UTC when empty).
func parseTime(raw, layout, zone string, arrival time.Time) (time.Time, error) {
	loc := time.UTC
	if zone != "" {
		l, err := time.LoadLocation(zone)
		if err != nil {
			return time.Time{}, err
		}
		loc = l
	}
	switch layout {
	case LayoutRFC3339:
		return time.Parse(time.RFC3339Nano, raw)
	case LayoutRFC3164:
		t, err := time.ParseInLocation("Jan 2 15:04:05", strings.Join(strings.Fields(raw), " "), loc)
		if err != nil {
			return time.Time{}, err
		}
		return nearestYear(t, arrival, loc), nil
	case LayoutUnix:
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return time.Time{}, err
		}
		if math.IsNaN(f) || f < minUnix || f > maxUnix {
			return time.Time{}, fmt.Errorf("it is not a time between the years 1 and 9999")
		}
		sec, frac := math.Modf(f)
		return time.Unix(int64(sec), int64(math.Round(frac*1e9))).UTC(), nil
	case LayoutUnixMS:
		ms, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return time.Time{}, err
		}
		if float64(ms) < minUnix*1000 || float64(ms) > maxUnix*1000 {
			return time.Time{}, fmt.Errorf("it is not a time between the years 1 and 9999")
		}
		return time.UnixMilli(ms).UTC(), nil
	}
	l, _ := strings.CutPrefix(layout, layoutGo)
	t, err := time.ParseInLocation(l, raw, loc)
	if err != nil {
		return time.Time{}, err
	}
	if t.Year() == 0 {
		t = nearestYear(t, arrival, loc)
	}
	return t, nil
}

// The unix seconds a stored timestamp can hold, the years 1 to 9999: a time
// outside them (or not a number at all) is unparsable rather than a row that
// lands at a wrapped instant or fails its insert.
const (
	minUnix = -62135596800
	maxUnix = 253402300799
)

// nearestYear places a yearless time in the year (arrival's, or one either
// side) that puts it nearest arrival.
func nearestYear(t, arrival time.Time, loc *time.Location) time.Time {
	y := arrival.In(loc).Year()
	best := time.Time{}
	for _, cand := range []int{y - 1, y, y + 1} {
		c := time.Date(cand, t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), loc)
		if best.IsZero() || absDuration(c.Sub(arrival)) < absDuration(best.Sub(arrival)) {
			best = c
		}
	}
	return best
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// mergeAttributes adds fields to a JSON object of attributes.
func mergeAttributes(attrs json.RawMessage, extra map[string]any) json.RawMessage {
	m := map[string]any{}
	if len(attrs) > 0 {
		_ = json.Unmarshal(attrs, &m)
	}
	for k, v := range extra {
		m[k] = v
	}
	return mustJSON(m)
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // maps of strings, numbers and booleans always encode
	}
	return b
}

// locate finds an emit's raw value in the payload by its one extractor.
func locate(ex Extract, p Payload) (string, error) {
	switch {
	case ex.OID != "":
		// The getter normalizes a response OID by stripping a leading dot, so
		// strip it on the lookup side too: a spec authored in the standard MIB
		// ".1.3.6..." form matches, not only the no-dot form.
		v, ok := p.Values[strings.TrimPrefix(ex.OID, ".")]
		if !ok {
			return "", fmt.Errorf("the response carries no value for OID %s", ex.OID)
		}
		return v, nil
	case ex.Key != "":
		v, ok := p.Values[ex.Key]
		if !ok {
			return "", fmt.Errorf("the response carries no value for key %q", ex.Key)
		}
		return v, nil
	case ex.Regex != "":
		re, err := compiled(ex.Regex)
		if err != nil {
			return "", fmt.Errorf("uncompilable regex: %v", err)
		}
		m := re.FindStringSubmatch(p.Text)
		if m == nil {
			return "", fmt.Errorf("regex %q does not match the response", ex.Regex)
		}
		if len(m) > 1 {
			return m[1], nil
		}
		return m[0], nil
	case ex.JSONPath != "":
		return jsonPath(p.JSON, ex.JSONPath)
	case ex.XPath != "":
		return xpathValue(p, ex.XPath)
	default:
		return "", fmt.Errorf("no extractor declared")
	}
}

// jsonPath walks a dotted path into a JSON document (the declared thin cut of
// JSONPath: object keys only, no filters or wildcards) and renders the leaf as
// a string. A number renders through float64, as an emit's value always has.
func jsonPath(doc []byte, path string) (string, error) {
	return jsonLeaf(doc, path, false)
}

// jsonLiteral is jsonPath with a number kept as its literal, so a large
// integer (an id past 2^53) reads exactly as the payload wrote it.
func jsonLiteral(doc []byte, path string) (string, error) {
	return jsonLeaf(doc, path, true)
}

func jsonLeaf(doc []byte, path string, literal bool) (string, error) {
	if len(doc) == 0 {
		return "", fmt.Errorf("the response carries no JSON body")
	}
	var cur any
	dec := json.NewDecoder(bytes.NewReader(doc))
	if literal {
		dec.UseNumber()
	}
	if err := dec.Decode(&cur); err != nil {
		return "", fmt.Errorf("the response is not JSON: %v", err)
	}
	// One document, as json.Unmarshal holds it: trailing data is not JSON.
	if _, err := dec.Token(); err != io.EOF {
		return "", fmt.Errorf("the response is not JSON: data after the document")
	}
	for _, step := range strings.Split(path, ".") {
		obj, ok := cur.(map[string]any)
		if !ok {
			return "", fmt.Errorf("path %q steps through a non-object", path)
		}
		cur, ok = obj[step]
		if !ok {
			return "", fmt.Errorf("path %q has no key %q", path, step)
		}
	}
	switch v := cur.(type) {
	case string:
		return v, nil
	case json.Number:
		return v.String(), nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(v), nil
	default:
		return "", fmt.Errorf("path %q lands on a non-scalar", path)
	}
}

// argPattern matches the request template's references: ${value} is the
// command's intended value, ${arg.key} a key of its params.
var argPattern = regexp.MustCompile(`\$\{([a-zA-Z0-9_.-]+)\}`)

// substituted renders one template value to a string and refuses a control
// character in it: a line protocol frames on \r\n, so a substituted value
// carrying a terminator would inject a second, unbound line onto the wire (a
// command outside the driver menu, invisible to the audit trail). A JSON number
// param renders without %v's %g exponent form, so a large or fractional preset
// is a plain decimal, never "1e+06"; an explicit JSON null is refused like an
// absent reference rather than rendering "<nil>".
func substituted(v any) (string, error) {
	var s string
	switch t := v.(type) {
	case nil:
		return "", fmt.Errorf("is null")
	case string:
		s = t
	case json.Number:
		s = t.String()
	case float64:
		s = strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		s = strconv.FormatBool(t)
	default:
		s = fmt.Sprintf("%v", t)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("carries a control character")
		}
	}
	return s, nil
}

// RenderRequest resolves a command binding's request template against one
// issued command: ${value} takes the intended value, ${arg.key} a param.
// A reference nothing supplies, or a value carrying a control character,
// refuses, so a half-rendered or injected line is never sent to a device.
func RenderRequest(req Request, value string, params map[string]any) (Request, error) {
	return RenderRequestTyped(req, value, nil, params)
}

// RenderRequestTyped is RenderRequest with the intended value's own JSON
// (typed): an http JSON body leaf that is exactly ${value} takes it with its
// type (an intended metric's number), where any other placement renders the
// text (#902). nil typed renders the text everywhere.
func RenderRequestTyped(req Request, value string, typed json.RawMessage, params map[string]any) (Request, error) {
	if req.hasHTTPFields() {
		return renderHTTP(req, value, typed, params)
	}
	render := func(s string) (string, error) {
		var fault error
		out := argPattern.ReplaceAllStringFunc(s, func(m string) string {
			ref := m[2 : len(m)-1]
			if ref == "value" {
				if value == "" {
					fault = fmt.Errorf("driver: request references ${value}, and the command carries none")
					return m
				}
				rendered, err := substituted(value)
				if err != nil {
					fault = fmt.Errorf("driver: request's ${value} %v", err)
					return m
				}
				return rendered
			}
			if key, ok := strings.CutPrefix(ref, "arg."); ok {
				v, present := params[key]
				if !present {
					fault = fmt.Errorf("driver: request references ${arg.%s}, and the command's params carry no %q", key, key)
					return m
				}
				rendered, err := substituted(v)
				if err != nil {
					fault = fmt.Errorf("driver: request's ${arg.%s} %v", key, err)
					return m
				}
				return rendered
			}
			fault = fmt.Errorf("driver: request references unknown template field %q", ref)
			return m
		})
		return out, fault
	}
	line, err := render(req.Line)
	if err != nil {
		return Request{}, err
	}
	path, err := render(req.Path)
	if err != nil {
		return Request{}, err
	}
	return Request{Get: req.Get, Line: line, Path: path, Reply: req.Reply, Retries: req.Retries}, nil
}

// RenderCommand renders a command binding's request for one issued command:
// the binding's transform (#1429) shapes the intended value into the
// device's units first, then RenderRequestTyped substitutes it, so a typed
// JSON leaf stays a number. Without a transform it is RenderRequestTyped. A
// transform on a value that is not a number refuses, so a half-scaled request
// never reaches a device.
func RenderCommand(b CommandBinding, value string, typed json.RawMessage, params map[string]any) (Request, error) {
	if b.Transform != nil && b.Transform.Scale != 0 {
		if value == "" {
			return Request{}, fmt.Errorf("driver: command %q scales its intended value, and the command carries none", b.CommandType)
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			return Request{}, fmt.Errorf("driver: command %q scales its intended value, and %q is not a number", b.CommandType, value)
		}
		value = strconv.FormatFloat(scaled(v, b.Transform.Scale), 'f', -1, 64)
		if len(typed) > 0 {
			typed = json.RawMessage(value)
		}
	}
	return RenderRequestTyped(b.Request, value, typed, params)
}
