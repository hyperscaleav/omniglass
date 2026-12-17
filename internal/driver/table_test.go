package driver_test

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// A table read (#2886, ADR-2877 points 3, 8 and 11): a records poll with no
// identity reads a table on its own component, each record one row, each
// row an instance of every emit's type. The row is named by the poll's
// declared instance key, else by its index; an empty declared name falls
// back to the index with a fault; two rows sharing a name land as
// `<name>#<index>` with a fault. A complete read says which rows it saw (the
// table lane), which a failed or capped read never does.

const portList = `{"ports":[{"id":"ge-0/0/1","speed":1000},{"id":"ge-0/0/2","speed":100},{"id":"ge-0/0/3","speed":10}]}`

func portsFunction() *driver.BakedFunction {
	return &driver.BakedFunction{
		Driver: "switch", Function: "ports",
		Request:  &driver.Request{Path: "/ports"},
		Records:  "ports",
		Instance: &driver.Extract{JSONPath: "id"},
		Emits:    []driver.BakedEmit{{Name: "link-speed", Lane: driver.LaneMetric, Extract: driver.Extract{JSONPath: "speed"}}},
	}
}

// rowsOf splits a table read into its samples by instance and the rows its
// table lane names.
func rowsOf(t *testing.T, emitted []driver.Emitted) (map[string]float64, []string) {
	t.Helper()
	samples := map[string]float64{}
	var rows []string
	tables := 0
	for _, e := range emitted {
		if e.Lane == driver.LaneTable {
			tables++
			rows = e.Rows
			continue
		}
		if e.Identity != nil {
			t.Fatalf("a table row carries an identity: %+v", e)
		}
		samples[e.Instance] = e.Value
	}
	if tables > 1 {
		t.Fatalf("emitted %d table reads, want one per read", tables)
	}
	return samples, rows
}

func TestATableReadLandsOneInstancePerRecord(t *testing.T) {
	emitted, faults := portsFunction().Interpret(jsonPayload(portList), time.Now())
	if len(faults) != 0 {
		t.Fatalf("faults %v", faults)
	}
	samples, rows := rowsOf(t, emitted)
	want := map[string]float64{"ge-0/0/1": 1000, "ge-0/0/2": 100, "ge-0/0/3": 10}
	if len(samples) != len(want) {
		t.Fatalf("samples by instance %v, want %v", samples, want)
	}
	for in, v := range want {
		if samples[in] != v {
			t.Fatalf("samples by instance %v, want %v", samples, want)
		}
	}
	if !slices.Equal(rows, []string{"ge-0/0/1", "ge-0/0/2", "ge-0/0/3"}) {
		t.Fatalf("the complete read saw rows %v, want every port in order", rows)
	}
}

func TestATableWithNoInstanceKeyNamesEachRowByItsIndex(t *testing.T) {
	fn := portsFunction()
	fn.Instance = nil
	emitted, faults := fn.Interpret(jsonPayload(portList), time.Now())
	if len(faults) != 0 {
		t.Fatalf("faults %v", faults)
	}
	samples, rows := rowsOf(t, emitted)
	if samples["0"] != 1000 || samples["1"] != 100 || samples["2"] != 10 || len(samples) != 3 {
		t.Fatalf("samples by instance %v, want each port at its index", samples)
	}
	if !slices.Equal(rows, []string{"0", "1", "2"}) {
		t.Fatalf("rows %v, want the indexes", rows)
	}
}

func TestAnEmptyRowNameFallsBackToItsIndexWithAFault(t *testing.T) {
	body := `{"ports":[{"id":"ge-0/0/1","speed":1000},{"id":"  ","speed":100},{"speed":10},{"id":"http","speed":1}]}`
	emitted, faults := portsFunction().Interpret(jsonPayload(body), time.Now())
	samples, rows := rowsOf(t, emitted)
	if samples["ge-0/0/1"] != 1000 || samples["1"] != 100 || samples["2"] != 10 || samples["3"] != 1 || len(samples) != 4 {
		t.Fatalf("samples by instance %v, want rows 1, 2 and 3 at their index", samples)
	}
	if !slices.Equal(rows, []string{"ge-0/0/1", "1", "2", "3"}) {
		t.Fatalf("rows %v", rows)
	}
	if len(faults) != 1 {
		t.Fatalf("faults %v, want one naming the rows that fell back", faults)
	}
	f := faults[0].Error()
	if !strings.Contains(f, `instance "id"`) || !strings.Contains(f, "3 of 4 records (records 2, 3, 4)") || !strings.Contains(f, "index") {
		t.Fatalf("fault %q, want it naming the instance key, the three records and the index fallback", f)
	}
}

func TestDuplicateRowNamesLandAtNameAndIndexWithAFault(t *testing.T) {
	body := `{"ports":[{"id":"lag","speed":1000},{"id":"ge-0/0/2","speed":100},{"id":"lag","speed":10}]}`
	emitted, faults := portsFunction().Interpret(jsonPayload(body), time.Now())
	samples, rows := rowsOf(t, emitted)
	if samples["lag#0"] != 1000 || samples["ge-0/0/2"] != 100 || samples["lag#2"] != 10 || len(samples) != 3 {
		t.Fatalf("samples by instance %v, want lag#0, ge-0/0/2 and lag#2", samples)
	}
	if !slices.Equal(rows, []string{"lag#0", "ge-0/0/2", "lag#2"}) {
		t.Fatalf("rows %v, want the read complete with the renamed rows", rows)
	}
	if len(faults) != 1 || !strings.Contains(faults[0].Error(), `"lag"`) || !strings.Contains(faults[0].Error(), "lag#0") {
		t.Fatalf("faults %v, want one naming the duplicate lag and where it landed", faults)
	}
	// A renamed row that meets a row already so named is renamed again, so
	// every row of one read is one instance.
	body = `{"ports":[{"id":"a","speed":1},{"id":"a","speed":2},{"id":"a#1","speed":3}]}`
	emitted, _ = portsFunction().Interpret(jsonPayload(body), time.Now())
	if _, rows = rowsOf(t, emitted); len(rows) != 3 || rows[0] == rows[1] || rows[1] == rows[2] || rows[0] == rows[2] {
		t.Fatalf("rows %v, want three distinct instances", rows)
	}
}

func TestAnEmptyTableIsACompleteReadOfNoRows(t *testing.T) {
	emitted, faults := portsFunction().Interpret(jsonPayload(`{"ports":[]}`), time.Now())
	if len(faults) != 0 || len(emitted) != 1 || emitted[0].Lane != driver.LaneTable || len(emitted[0].Rows) != 0 {
		t.Fatalf("emitted %+v faults %v, want one table read of no rows", emitted, faults)
	}
}

// A failed or capped read changes no instance (ADR-2877 point 4): it says
// nothing of which rows exist.
func TestAnIncompleteReadSaysNothingOfItsRows(t *testing.T) {
	emitted, faults := portsFunction().Interpret(jsonPayload(`{"interfaces":[]}`), time.Now())
	if len(faults) != 1 || len(emitted) != 0 {
		t.Fatalf("a read whose records miss: emitted %+v faults %v, want one fault and nothing", emitted, faults)
	}
	var b strings.Builder
	b.WriteString(`{"ports":[`)
	for i := 0; i < driver.MaxRecords+1; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"id":"p` + strconv.Itoa(i) + `","speed":1}`)
	}
	b.WriteString(`]}`)
	emitted, faults = portsFunction().Interpret(jsonPayload(b.String()), time.Now())
	if _, rows := rowsOf(t, emitted); rows != nil {
		t.Fatalf("a capped read named %d rows, want no table read", len(rows))
	}
	if len(faults) != 1 || !strings.Contains(faults[0].Error(), "not read") {
		t.Fatalf("faults %v, want the cap's", faults)
	}
}

// An identified records poll still fans out (#1386): its records carry
// their identity, at the empty instance, and it reads no table.
func TestAnIdentifiedRecordsPollReadsNoTable(t *testing.T) {
	emitted, faults := roomsFunction().Interpret(jsonPayload(roomList), time.Now())
	if len(faults) != 0 {
		t.Fatalf("faults %v", faults)
	}
	for _, e := range emitted {
		if e.Lane == driver.LaneTable || e.Instance != "" || e.Identity == nil {
			t.Fatalf("an identified record emitted %+v, want its identity at the empty instance and no table read", e)
		}
	}
}

func TestATableFunctionBakesItsInstanceKey(t *testing.T) {
	b, err := json.Marshal(portsFunction())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"instance":{"jsonpath":"id"}`) {
		t.Fatalf("baked %s, want the instance key", b)
	}
	back, err := driver.ParseBaked(b)
	if err != nil || back.Instance == nil || back.Instance.JSONPath != "id" {
		t.Fatalf("a table function round-trips to %+v (%v)", back, err)
	}
}

// tableHTTPSpec is httpSpec with a table poll: ports read off /ports, each
// named by its id.
func tableHTTPSpec() *driver.Spec {
	s := httpSpec()
	s.Polls = append(s.Polls, driver.Poll{
		Name: "ports", Schedule: driver.Schedule{Every: "30s"},
		Request:  driver.Request{Path: "/ports"},
		Records:  "ports",
		Row:      "port",
		Instance: &driver.Extract{JSONPath: "id"},
		Emits:    []driver.Emit{{Name: "volume", Extract: driver.Extract{JSONPath: "speed"}}},
	})
	return s
}

func TestATableSpecValidates(t *testing.T) {
	if err := tableHTTPSpec().Validate(identityCatalog()); err != nil {
		t.Fatalf("a table poll refused: %v", err)
	}
	s := tableHTTPSpec()
	s.Polls[len(s.Polls)-1].Instance = nil
	if err := s.Validate(identityCatalog()); err != nil {
		t.Fatalf("a table poll named by index refused: %v", err)
	}
}

// ADR-2877 point 11, as amended by ADR-2865: one poll may carry an identity and
// an instance, each record fanned out to the owner its identity names as a row
// of that owner's table, so a row noun is admitted on it.
func TestIdentityAndInstanceOnOnePollAreAccepted(t *testing.T) {
	s := tableHTTPSpec()
	p := &s.Polls[len(s.Polls)-1]
	p.RecordKey = &driver.RecordKeySpec{Key: "ucc-room-id", Extract: driver.Extract{JSONPath: "room"}}
	p.Row = "port"
	if err := s.Validate(identityCatalog()); err != nil {
		t.Fatalf("a poll declaring identity and instance = %v, want it accepted", err)
	}
	// An expiry still needs a table on the poll's own component.
	p.Expiry = "48h"
	if err := s.Validate(identityCatalog()); err == nil || !strings.Contains(err.Error(), "expiry") {
		t.Fatalf("an expiry on an identified table = %v, want refused naming expiry", err)
	}
}

// An identified table read (ADR-2865) lands each record at its row's instance on
// the owner its identity names: a room with two cameras holds two instances, a
// second room's row of the same name is its own; a name shared within one owner
// lands suffixed by its position among that owner's rows, with a fault; and no table lane is emitted, since a complete
// read's account of rows is the poll's own component's.
func TestAnIdentifiedTableLandsEachRowOnItsOwner(t *testing.T) {
	fn := &driver.BakedFunction{
		Driver: "ucc", Function: "peripherals", Request: &driver.Request{Path: "/p"},
		Records: "peripherals", RecordKey: &driver.RecordKeySpec{Key: "ucc-room-id", Extract: driver.Extract{JSONPath: "room_id"}},
		Instance: &driver.Extract{JSONPath: "id"},
		Emits:    []driver.BakedEmit{{Name: "video-input", Lane: driver.LaneProperty, Extract: driver.Extract{JSONPath: "name"}}},
	}
	body := `{"peripherals":[{"room_id":"r1","id":"cam-a","name":"A"},{"room_id":"r1","id":"cam-b","name":"B"},` +
		`{"room_id":"r2","id":"cam-a","name":"C"},{"room_id":"r2","id":"mic","name":"D"},{"room_id":"r2","id":"mic","name":"E"}]}`
	got, faults := fn.Interpret(jsonPayload(body), time.Now())
	at := map[string]string{}
	for _, e := range got {
		if e.Lane == driver.LaneTable {
			t.Fatalf("an identified table emitted a table lane: %+v", e)
		}
		if e.Identity == nil {
			t.Fatalf("a row with no identity: %+v", e)
		}
		at[e.Identity.Value+"/"+e.Instance] = e.Text
	}
	want := map[string]string{"r1/cam-a": "A", "r1/cam-b": "B", "r2/cam-a": "C", "r2/mic#1": "D", "r2/mic#2": "E"}
	if len(at) != len(want) {
		t.Fatalf("rows = %v, want %v", at, want)
	}
	for k, v := range want {
		if at[k] != v {
			t.Errorf("%s = %q, want %q (all %v)", k, at[k], v, at)
		}
	}
	if len(faults) != 1 || !strings.Contains(faults[0].Error(), `"mic"`) {
		t.Errorf("faults = %v, want one naming the shared mic", faults)
	}
}

func TestTableRefusals(t *testing.T) {
	cases := []struct {
		name string
		spec func() *driver.Spec
		want []string
	}{
		{"an instance with no records", func() *driver.Spec {
			s := tableHTTPSpec()
			s.Polls[len(s.Polls)-1].Records = ""
			return s
		}, []string{"instance", "records"}},
		{"an instance read by regex", func() *driver.Spec {
			s := tableHTTPSpec()
			s.Polls[len(s.Polls)-1].Instance = &driver.Extract{Regex: `"id":"([^"]+)"`}
			return s
		}, []string{"instance", "jsonpath"}},
		{"an instance with no extract", func() *driver.Spec {
			s := tableHTTPSpec()
			s.Polls[len(s.Polls)-1].Instance = &driver.Extract{}
			return s
		}, []string{"instance", "jsonpath"}},
		{"a table emit naming a static instance", func() *driver.Spec {
			s := tableHTTPSpec()
			s.Polls[len(s.Polls)-1].Emits[0].Name = "volume[main]"
			return s
		}, []string{"volume[main]", "row"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.spec().Validate(identityCatalog())
			for _, w := range tc.want {
				if err == nil || !strings.Contains(err.Error(), w) {
					t.Fatalf("err = %v, want a refusal naming %q", err, w)
				}
			}
		})
	}
}

// A duplicate's `<name>#<index>` is held to an instance's bounds (#2886
// review): a 256-byte name shared by two rows lands cut to fit with its
// suffix, never as an instance the server refuses, which would drop the
// whole read.
func TestADuplicateLongNameStaysWithinAnInstancesBounds(t *testing.T) {
	long := strings.Repeat("p", driver.MaxIdentityValue)
	body := `{"ports":[{"id":"` + long + `","speed":1},{"id":"` + long + `","speed":2}]}`
	emitted, _ := portsFunction().Interpret(jsonPayload(body), time.Now())
	_, rows := rowsOf(t, emitted)
	if len(rows) != 2 || rows[0] == rows[1] {
		t.Fatalf("rows %v, want two distinct instances", rows)
	}
	for _, r := range rows {
		if err := driver.ValidIdentity(driver.Identity{Key: "instance", Value: r}); err != nil {
			t.Fatalf("row %q (%d bytes) is no valid instance: %v", r, len(r), err)
		}
	}
}

// A table read must say what one row is (#3092): the console groups a
// table's instances by that noun, so a poll reading a table with no row is
// refused naming the poll and the fix. A poll reading no table may omit it.
func TestATableReadMustNameItsRow(t *testing.T) {
	s := tableHTTPSpec()
	s.Polls[len(s.Polls)-1].Row = ""
	err := s.Validate(identityCatalog())
	name := s.Polls[len(s.Polls)-1].Name
	if err == nil || !strings.Contains(err.Error(), `poll "`+name+`"`) || !strings.Contains(err.Error(), "row") || !strings.Contains(err.Error(), "declare") {
		t.Fatalf("a table read with no row = %v, want a refusal naming the poll %q and the fix", err, name)
	}
	s = tableHTTPSpec()
	s.Polls[len(s.Polls)-1].Row = "port"
	if err := s.Validate(identityCatalog()); err != nil {
		t.Fatalf("a table read naming its row refused: %v", err)
	}
	st := instanceSpec([]string{"fan-speed[intake]"}, []string{"fan-speed[intake]"})
	if err := st.Validate(fanCatalog()); err != nil {
		t.Fatalf("a poll reading no table and no row refused: %v", err)
	}
}

// A table's expiry (#2887, ADR-2877 point 4): how long after a missing row
// was last observed it ends, declared on the table's poll, 7 days when
// absent. Only a poll that reads a table declares one, and it is a duration
// of a minute to a year.
func TestATableDeclaresItsExpiry(t *testing.T) {
	s := tableHTTPSpec()
	p := &s.Polls[len(s.Polls)-1]
	if got := p.ExpiryOr(); got != 7*24*time.Hour {
		t.Fatalf("an undeclared expiry = %v, want the 7 day default", got)
	}
	p.Expiry = "36h"
	if err := s.Validate(identityCatalog()); err != nil {
		t.Fatalf("a table poll with an expiry refused: %v", err)
	}
	if got := p.ExpiryOr(); got != 36*time.Hour {
		t.Fatalf("a declared expiry = %v, want 36h", got)
	}
	for _, c := range []struct {
		name, expiry string
		mutate       func(*driver.Poll)
		want         string
	}{
		{"not a duration", "a week", nil, "expiry"},
		{"under a minute", "30s", nil, "expiry"},
		{"over a year", "8761h", nil, "expiry"},
		{"on a poll that reads no table", "36h", func(p *driver.Poll) { p.Records, p.Instance = "", nil }, "reads no table"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := tableHTTPSpec()
			p := &s.Polls[len(s.Polls)-1]
			p.Expiry = c.expiry
			if c.mutate != nil {
				c.mutate(p)
			}
			err := s.Validate(identityCatalog())
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "expiry") {
				t.Fatalf("expiry %q = %v, want a refusal naming %q", c.expiry, err, c.want)
			}
		})
	}
}

// A table read's row noun (#2889, the architect's ruling of 2026-11-29 on
// #2910): what one row of the poll's table is, said by the console for its
// column, its counts and its remove dialog ("outlet", "port"). Optional; a
// lowercase word of at most 20 letters, declared only on a poll that names
// rows (a table read, or one whose emits declare static instances).
func TestATableReadNamesItsRow(t *testing.T) {
	s := tableHTTPSpec()
	s.Polls[len(s.Polls)-1].Row = "port"
	if err := s.Validate(identityCatalog()); err != nil {
		t.Fatalf("a table poll naming its row refused: %v", err)
	}
	st := instanceSpec([]string{"fan-speed[intake]", "fan-speed[exhaust]"}, []string{"fan-speed[intake]"})
	st.Polls[0].Row = "fan"
	if err := st.Validate(fanCatalog()); err != nil {
		t.Fatalf("a poll of static instances naming its row refused: %v", err)
	}
	for _, c := range []struct {
		name, row string
		mutate    func(*driver.Poll)
		want      string
	}{
		{"capitalized", "Port", nil, "lowercase"},
		{"two words", "power outlet", nil, "lowercase"},
		{"a digit", "port2", nil, "lowercase"},
		{"a hyphen", "poe-port", nil, "lowercase"},
		{"too long", strings.Repeat("p", 21), nil, "20"},
		{"on a poll that names no rows", "port", func(p *driver.Poll) { p.Records, p.Instance = "", nil }, "names no rows"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := tableHTTPSpec()
			p := &s.Polls[len(s.Polls)-1]
			p.Row = c.row
			if c.mutate != nil {
				c.mutate(p)
			}
			err := s.Validate(identityCatalog())
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "row") {
				t.Fatalf("row %q = %v, want a refusal naming %q", c.row, err, c.want)
			}
		})
	}
}
