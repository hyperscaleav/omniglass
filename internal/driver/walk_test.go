package driver_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// An snmp walk (#2853, ADR-2877 points 3, 7 and 8): a poll declares the
// columns of one table, each row an instance of every column emit's type,
// named by a declared name column of the same row (ifName) else by its OID
// index. A complete walk says which rows it saw (the table lane); a capped
// walk lands the rows it read, faults naming the cap and says nothing of
// which rows exist. A get beside the walk is a second read in the same task.

const (
	ifName       = "1.3.6.1.2.1.31.1.1.1.1"
	ifOperStatus = "1.3.6.1.2.1.2.2.1.8"
	sysUpTime    = "1.3.6.1.2.1.1.3.0"
)

// walkSpec is an snmp driver walking the interfaces' oper status, named by
// ifName, beside a get of the uptime.
func walkSpec() *driver.Spec {
	s := snmpSpec()
	s.Polls[0].Request = driver.Request{Get: []string{sysUpTime}, Walk: &driver.Walk{Columns: []string{ifName, ifOperStatus}}}
	s.Polls[0].Instance = &driver.Extract{OID: ifName}
	s.Polls[0].Row = "interface"
	s.Polls[0].Emits = []driver.Emit{
		{Name: "uptime", Extract: driver.Extract{OID: sysUpTime}},
		{Name: "video-input", Extract: driver.Extract{OID: ifOperStatus}},
	}
	return s
}

func TestAWalkPollValidates(t *testing.T) {
	if err := walkSpec().Validate(catalog()); err != nil {
		t.Fatalf("a walk beside a get refused: %v", err)
	}
	only := walkSpec()
	only.Polls[0].Request.Get = nil
	only.Polls[0].Emits = only.Polls[0].Emits[1:]
	if err := only.Validate(catalog()); err != nil {
		t.Fatalf("a walk with no get refused: %v", err)
	}
	unnamed := walkSpec()
	unnamed.Polls[0].Instance = nil
	if err := unnamed.Validate(catalog()); err != nil {
		t.Fatalf("a walk naming its rows by their index refused: %v", err)
	}
}

func TestAWalkPollIsHeldToItsShape(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*driver.Spec)
		want string
	}{
		{"no columns", func(s *driver.Spec) { s.Polls[0].Request.Walk.Columns = nil }, "names no column"},
		{"a malformed column", func(s *driver.Spec) { s.Polls[0].Request.Walk.Columns[1] = "1.3.x" }, "not a numeric OID"},
		{"a column twice", func(s *driver.Spec) { s.Polls[0].Request.Walk.Columns[1] = ifName }, "twice"},
		{"a column under another", func(s *driver.Spec) { s.Polls[0].Request.Walk.Columns[1] = ifName + ".7" }, "under"},
		{"a row cap past the most", func(s *driver.Spec) { s.Polls[0].Request.Walk.MaxRows = driver.HardMaxWalkRows + 1 }, "max_rows"},
		{"a negative row cap", func(s *driver.Spec) { s.Polls[0].Request.Walk.MaxRows = -1 }, "max_rows"},
		{"repetitions past the most", func(s *driver.Spec) { s.Polls[0].Request.Walk.MaxRepetitions = driver.MaxWalkRepetitions + 1 }, "max_repetitions"},
		{"an emit reading neither a column nor a get", func(s *driver.Spec) { s.Polls[0].Emits[1].Extract.OID = "1.3.6.1.2.1.2.2.1.9" }, "neither"},
		{"a get OID that is a column", func(s *driver.Spec) { s.Polls[0].Request.Get = append(s.Polls[0].Request.Get, ifOperStatus) }, "both"},
		{"a name column not walked", func(s *driver.Spec) { s.Polls[0].Instance.OID = "1.3.6.1.2.1.2.2.1.2" }, "walk's columns"},
		{"a name read by jsonpath", func(s *driver.Spec) { s.Polls[0].Instance = &driver.Extract{JSONPath: "id"} }, "oid"},
		{"a column emit naming a static instance", func(s *driver.Spec) { s.Polls[0].Emits[1].Name = "video-input[1]" }, "drop the suffix"},
		{"an emit mixing a column and a scalar", func(s *driver.Spec) {
			s.Polls[0].Emits = append(s.Polls[0].Emits, driver.Emit{Log: &driver.LogEmit{},
				Message: &driver.Field{Extract: &driver.Extract{OID: ifName}},
				TS:      &driver.TimeField{Extract: driver.Extract{OID: sysUpTime}, Layout: "unix"}})
		}, "one read"},
	}
	for _, c := range cases {
		s := walkSpec()
		c.mut(s)
		err := s.Validate(catalog())
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want a refusal naming %q", c.name, err, c.want)
		}
	}
	other := validSpec()
	other.Polls[0].Request.Walk = &driver.Walk{Columns: []string{ifName}}
	other.Polls[0].Row = "interface"
	if err := other.Validate(catalog()); err == nil || !strings.Contains(err.Error(), "walk") {
		t.Fatalf("a walk over tcp = %v, want refused naming walk", err)
	}
	noWalk := snmpSpec()
	noWalk.Polls[0].Instance = &driver.Extract{OID: "1.3"}
	if err := noWalk.Validate(catalog()); err == nil || !strings.Contains(err.Error(), "instance") {
		t.Fatalf("an snmp instance with no walk = %v, want refused naming instance", err)
	}
	if got := (driver.Walk{}).MaxRowsOr(); got != driver.DefaultMaxWalkRows || driver.DefaultMaxWalkRows != 10000 || driver.HardMaxWalkRows != 100000 {
		t.Fatalf("the row cap defaults to %d (most %d), want ADR-2877 point 7's 10,000 and 100,000", got, driver.HardMaxWalkRows)
	}
}

// walkFunction is walkSpec baked, as the outpost receives it.
func walkFunction(named bool) *driver.BakedFunction {
	fn := &driver.BakedFunction{
		Driver: "switch", Function: "ports",
		Request: &driver.Request{Get: []string{sysUpTime}, Walk: &driver.Walk{Columns: []string{ifName, "." + ifOperStatus}}},
		Emits: []driver.BakedEmit{
			{Name: "uptime", Lane: driver.LaneMetric, Extract: driver.Extract{OID: sysUpTime}},
			{Name: "link-state", Lane: driver.LaneProperty, Extract: driver.Extract{OID: "." + ifOperStatus},
				Transform: &driver.Transform{Map: map[string]string{"1": "up", "2": "down"}}},
		},
	}
	if named {
		fn.Instance = &driver.Extract{OID: ifName}
	}
	return fn
}

func ports(rows map[string][2]string) *driver.Walked {
	w := &driver.Walked{Columns: map[string]map[string]string{ifName: {}, ifOperStatus: {}}}
	for idx, r := range rows {
		if r[0] != "-" {
			w.Columns[ifName][idx] = r[0]
		}
		w.Columns[ifOperStatus][idx] = r[1]
	}
	return w
}

// walkRows splits a walk's emits into its scalars, its rows by instance and
// the rows its table read names.
func walkRows(t *testing.T, emitted []driver.Emitted) (scalars, rows map[string]string, read []string, tables int) {
	t.Helper()
	scalars, rows = map[string]string{}, map[string]string{}
	for _, e := range emitted {
		switch {
		case e.Lane == driver.LaneTable:
			tables++
			read = e.Rows
		case e.Name == "uptime":
			scalars[e.Instance] = strconv.FormatFloat(e.Value, 'f', -1, 64)
		default:
			rows[e.Instance] = e.Text
		}
	}
	return scalars, rows, read, tables
}

func TestAWalkLandsOneInstancePerRowNamedByItsNameColumn(t *testing.T) {
	p := driver.Payload{Values: map[string]string{sysUpTime: "500"},
		Walked: ports(map[string][2]string{"10101": {"Gi1/0/1", "1"}, "10102": {"Gi1/0/2", "2"}, "10103": {"Gi1/0/3", "1"}})}
	emitted, faults := walkFunction(true).Interpret(p, time.Now())
	if len(faults) != 0 {
		t.Fatalf("faults %v", faults)
	}
	_, rows, read, tables := walkRows(t, emitted)
	want := map[string]string{"Gi1/0/1": "up", "Gi1/0/2": "down", "Gi1/0/3": "up"}
	if len(rows) != 3 || rows["Gi1/0/1"] != "up" || rows["Gi1/0/2"] != "down" || rows["Gi1/0/3"] != "up" {
		t.Fatalf("rows %v, want %v", rows, want)
	}
	if tables != 1 || !slices.Equal(read, []string{"Gi1/0/1", "Gi1/0/2", "Gi1/0/3"}) {
		t.Fatalf("table read %v (%d), want the three names in index order", read, tables)
	}
}

func TestAWalkWithNoNameColumnNamesItsRowsByIndex(t *testing.T) {
	w := &driver.Walked{Columns: map[string]map[string]string{ifName: {}, ifOperStatus: {"2": "1", "10": "2", "9.1": "1"}}}
	emitted, faults := walkFunction(false).Interpret(driver.Payload{Walked: w, Values: map[string]string{sysUpTime: "1"}}, time.Now())
	if len(faults) != 0 {
		t.Fatalf("faults %v", faults)
	}
	_, rows, read, _ := walkRows(t, emitted)
	if len(rows) != 3 || rows["2"] != "up" || rows["10"] != "down" || rows["9.1"] != "up" {
		t.Fatalf("rows %v, want each at its OID index", rows)
	}
	if !slices.Equal(read, []string{"2", "9.1", "10"}) {
		t.Fatalf("the read's rows %v, want them in OID order", read)
	}
}

func TestAWalkRowWithAnEmptyNameFallsBackToItsIndex(t *testing.T) {
	p := driver.Payload{Values: map[string]string{sysUpTime: "1"},
		Walked: ports(map[string][2]string{"1": {"Gi1/0/1", "1"}, "2": {"  ", "1"}, "3": {"-", "2"}})}
	emitted, faults := walkFunction(true).Interpret(p, time.Now())
	_, rows, read, tables := walkRows(t, emitted)
	if rows["Gi1/0/1"] != "up" || rows["2"] != "up" || rows["3"] != "down" {
		t.Fatalf("rows %v, want the unnamed rows at their index", rows)
	}
	if tables != 1 || !slices.Equal(read, []string{"Gi1/0/1", "2", "3"}) {
		t.Fatalf("a read with unnamed rows is still complete: %v (%d)", read, tables)
	}
	if len(faults) != 1 || !strings.Contains(faults[0].Error(), "named no row on 2 of 3 rows") || !strings.Contains(faults[0].Error(), ifName) {
		t.Fatalf("faults %v, want one counting the two unnamed rows and naming the column", faults)
	}
}

func TestTwoWalkRowsSharingANameLandAsNameHashIndex(t *testing.T) {
	p := driver.Payload{Values: map[string]string{sysUpTime: "1"},
		Walked: ports(map[string][2]string{"1": {"uplink", "1"}, "7": {"uplink", "2"}, "8": {"Gi1/0/8", "1"}})}
	emitted, faults := walkFunction(true).Interpret(p, time.Now())
	_, rows, read, tables := walkRows(t, emitted)
	if rows["uplink#1"] != "up" || rows["uplink#7"] != "down" || rows["Gi1/0/8"] != "up" {
		t.Fatalf("rows %v, want the shared name suffixed by each row's OID index", rows)
	}
	if tables != 1 || len(read) != 3 {
		t.Fatalf("a read with a duplicate is still complete: %v", read)
	}
	if len(faults) != 1 || !strings.Contains(faults[0].Error(), `"uplink" on 2 rows, landed as uplink#1, uplink#7`) {
		t.Fatalf("faults %v, want one naming the duplicate", faults)
	}
}

func TestACappedWalkLandsItsRowsFaultsNamingTheCapAndReadsNoTable(t *testing.T) {
	p := driver.Payload{Values: map[string]string{sysUpTime: "1"},
		Walked: ports(map[string][2]string{"1": {"Gi1/0/1", "1"}, "2": {"Gi1/0/2", "1"}})}
	p.Walked.Capped = 2
	emitted, faults := walkFunction(true).Interpret(p, time.Now())
	scalars, rows, _, tables := walkRows(t, emitted)
	if len(rows) != 2 || tables != 0 {
		t.Fatalf("a capped walk landed rows %v and %d table reads, want the two rows and none", rows, tables)
	}
	if len(scalars) != 1 {
		t.Fatalf("the get beside a capped walk landed %v", scalars)
	}
	if len(faults) != 1 || !strings.Contains(faults[0].Error(), "max_rows") || !strings.Contains(faults[0].Error(), "cap of 2 rows") {
		t.Fatalf("faults %v, want one naming the cap", faults)
	}
}

// A walk and a get are two reads in one task: the get lands at the empty
// instance whatever the walk does, and a walk that was not read (its fetch
// faulted, which the collector reports) lands no row and no table read.
func TestAWalkAndAGetAreTwoReads(t *testing.T) {
	p := driver.Payload{Values: map[string]string{sysUpTime: "500"},
		Walked: ports(map[string][2]string{"1": {"Gi1/0/1", "1"}})}
	scalars, rows, _, tables := walkRows(t, must(walkFunction(true).Interpret(p, time.Now())))
	if scalars[""] != "500" || len(scalars) != 1 || len(rows) != 1 || tables != 1 {
		t.Fatalf("both read: scalars %v rows %v tables %d", scalars, rows, tables)
	}
	emitted, faults := walkFunction(true).Interpret(driver.Payload{Values: map[string]string{sysUpTime: "500"}}, time.Now())
	scalars, rows, _, tables = walkRows(t, emitted)
	if len(faults) != 0 || len(scalars) != 1 || len(rows) != 0 || tables != 0 {
		t.Fatalf("the walk unread: scalars %v rows %v tables %d faults %v, want the get alone", scalars, rows, tables, faults)
	}
	emitted, faults = walkFunction(true).Interpret(driver.Payload{Walked: p.Walked}, time.Now())
	scalars, rows, _, tables = walkRows(t, emitted)
	if len(faults) != 0 || len(scalars) != 0 || len(rows) != 1 || tables != 1 {
		t.Fatalf("the get unread: scalars %v rows %v tables %d faults %v, want the walk alone", scalars, rows, tables, faults)
	}
}

func TestAWalkRowMissingAColumnFaultsThatEmitAndStaysComplete(t *testing.T) {
	w := &driver.Walked{Columns: map[string]map[string]string{ifName: {"1": "a", "2": "b"}, ifOperStatus: {"1": "1"}}}
	emitted, faults := walkFunction(true).Interpret(driver.Payload{Walked: w}, time.Now())
	_, rows, read, tables := walkRows(t, emitted)
	if len(rows) != 1 || tables != 1 || !slices.Equal(read, []string{"a", "b"}) {
		t.Fatalf("rows %v, read %v (%d)", rows, read, tables)
	}
	if len(faults) != 1 || !strings.Contains(faults[0].Error(), `emit "link-state" faulted on 1 of 2 rows`) {
		t.Fatalf("faults %v, want the missing cell named on its emit", faults)
	}
}

func must(e []driver.Emitted, faults []error) []driver.Emitted {
	if len(faults) != 0 {
		panic(faults)
	}
	return e
}

// A walk with no get beside it reads its constant emits (a log line whose
// message is a value) once per walk, as a poll with no request field to
// read reads them: no get means no get to wait for (review of #2853).
func TestAWalkWithNoGetStillLandsItsConstantEmits(t *testing.T) {
	fn := walkFunction(false)
	fn.Request.Get = nil
	fn.Emits = append(fn.Emits[1:], driver.BakedEmit{Lane: driver.LaneLog, Message: &driver.Field{Value: "walked"}, Log: &driver.LogEmit{}})
	emitted, faults := fn.Interpret(driver.Payload{Walked: ports(map[string][2]string{"1": {"a", "1"}})}, time.Now())
	logs := 0
	for _, e := range emitted {
		if e.Lane == driver.LaneLog && e.Text == "walked" {
			logs++
		}
	}
	if len(faults) != 0 || logs != 1 {
		t.Fatalf("logs %d faults %v, want the constant log once", logs, faults)
	}
}
