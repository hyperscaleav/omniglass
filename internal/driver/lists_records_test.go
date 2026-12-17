package driver_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// lists_records (#3633): a poll that returns the whole list of a service's
// records says which records a complete read saw. Only a read that got every
// record and named each one counts.

func listing(fn *driver.BakedFunction) *driver.BakedFunction {
	fn.ListsRecords = true
	return fn
}

func recordRead(t *testing.T, emitted []driver.Emitted) *driver.Emitted {
	t.Helper()
	var got *driver.Emitted
	for i := range emitted {
		if emitted[i].Lane == driver.LaneRecordRead {
			if got != nil {
				t.Fatal("two record reads in one run")
			}
			got = &emitted[i]
		}
	}
	return got
}

func TestACompleteListNamesEveryRecordItSaw(t *testing.T) {
	emitted, faults := listing(roomsFunction()).Interpret(jsonPayload(roomList), time.Now())
	if len(faults) != 0 {
		t.Fatalf("faults %v", faults)
	}
	got := recordRead(t, emitted)
	if got == nil || got.Name != "ucc-room-id" || strings.Join(got.Rows, ",") != "r1,r2" {
		t.Fatalf("record read %+v, want ucc-room-id with r1 and r2", got)
	}
}

func TestAnEmptyListIsACompleteReadOfNoRecords(t *testing.T) {
	emitted, _ := listing(roomsFunction()).Interpret(jsonPayload(`{"rooms":[]}`), time.Now())
	got := recordRead(t, emitted)
	if got == nil || len(got.Rows) != 0 {
		t.Fatalf("record read %+v, want one with no records", got)
	}
}

func TestAPollThatDoesNotListSaysNothingOfWhatIsMissing(t *testing.T) {
	emitted, _ := roomsFunction().Interpret(jsonPayload(roomList), time.Now())
	if recordRead(t, emitted) != nil {
		t.Fatal("a poll without lists_records made a record read")
	}
}

func TestAListWithAnUnnamedRecordIsNotComplete(t *testing.T) {
	emitted, faults := listing(roomsFunction()).Interpret(jsonPayload(`{"rooms":[{"state":"idle"},{"id":"r2","state":"idle"}]}`), time.Now())
	if len(faults) == 0 {
		t.Fatal("want the fault for the record with no id")
	}
	if recordRead(t, emitted) != nil {
		t.Fatal("a list with a record it could not name made a record read")
	}
}

func TestACappedListIsNotComplete(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"rooms":[`)
	for i := 0; i < driver.MaxRecords+2; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"id":"r` + strings.Repeat("x", 1) + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+(i/676)%26)) + `"}`)
	}
	b.WriteString(`]}`)
	emitted, faults := listing(roomsFunction()).Interpret(jsonPayload(b.String()), time.Now())
	if len(faults) == 0 {
		t.Fatal("want the cap's fault")
	}
	if recordRead(t, emitted) != nil {
		t.Fatal("a capped list made a record read")
	}
}

func TestListsRecordsIsHeldToItsShape(t *testing.T) {
	s := identifiedHTTPSpec()
	s.Polls[len(s.Polls)-1].ListsRecords = true
	if err := s.Validate(identityCatalog()); err != nil {
		t.Fatalf("a poll with records and a record_key refused: %v", err)
	}
	// Not on a poll with no records.
	plain := httpSpec()
	plain.Polls[0].ListsRecords = true
	if err := plain.Validate(identityCatalog()); err == nil || !strings.Contains(err.Error(), "lists_records") {
		t.Fatalf("err = %v, want lists_records refused on a poll with no records", err)
	}
	// Not on a table poll: records with no record_key.
	table := identifiedHTTPSpec()
	p := &table.Polls[len(table.Polls)-1]
	p.RecordKey, p.Row, p.ListsRecords = nil, "room", true
	if err := table.Validate(identityCatalog()); err == nil || !strings.Contains(err.Error(), "lists_records") {
		t.Fatalf("err = %v, want lists_records refused on a table poll", err)
	}
	// One poll per key.
	two := identifiedHTTPSpec()
	again := two.Polls[len(two.Polls)-1]
	again.Name = "rooms-again"
	two.Polls[len(two.Polls)-1].ListsRecords = true
	again.ListsRecords = true
	two.Polls = append(two.Polls, again)
	if err := two.Validate(identityCatalog()); err == nil || !strings.Contains(err.Error(), "only one poll lists") {
		t.Fatalf("err = %v, want a second listing poll for one key refused", err)
	}
}
