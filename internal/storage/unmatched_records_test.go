package storage_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestUnmatchedRecords: a record no relationship names is kept,
// never dropped and never filed on the service as a sample (#1282,
// ADR-1282 point 7): one row per service, key and value, whose count grows
// with a steady stream, landed under the batch's receipt (a redelivery counts
// nothing twice), bounded per service with the least recently heard evicted,
// aged out after seven days, and read only inside the caller's component read.
func TestUnmatchedRecords(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newWriterFixture(t)
	all := scope.Set{All: true}
	if _, err := f.gw.CreatePropertyType(f.ctx, "", storage.PropertyTypeSpec{Name: "test-room-id", DataType: "string"}); err != nil {
		t.Fatalf("create the match key: %v", err)
	}
	comp, err := f.gw.GetComponent(f.ctx, "disp-1", all)
	if err != nil {
		t.Fatalf("get the service: %v", err)
	}
	t0 := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	land := func(id string, us ...storage.UnmatchedRecordWrite) {
		t.Helper()
		if _, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: id, Writer: storage.PushWriter(), Unmatched: us}); err != nil {
			t.Fatalf("land %s: %v", id, err)
		}
	}
	heard := func(value string, n int64, at time.Time, keys ...string) storage.UnmatchedRecordWrite {
		return storage.UnmatchedRecordWrite{ManagedByID: comp.ID, Key: "test-room-id", Value: value, Count: n, FirstAt: at, LastAt: at, Keys: keys}
	}

	land("b1", heard("r-9", 2, t0, "call-state"))
	land("b2", heard("r-9", 3, t0.Add(10*time.Second), "call-started", "call-state"))
	land("b2", heard("r-9", 3, t0.Add(10*time.Second), "call-started")) // a redelivery
	got, err := f.gw.ListUnmatchedRecords(f.ctx, "disp-1", all, all)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("a steady stream of one record reads as %d rows, want one: %+v", len(got), got)
	}
	u := got[0]
	if u.Key != "test-room-id" || u.Value != "r-9" || u.Count != 5 {
		t.Errorf("row = %+v, want test-room-id r-9 heard 5 times (the redelivery counted once)", u)
	}
	if !u.FirstHeardAt.Equal(t0) || !u.LastHeardAt.Equal(t0.Add(10*time.Second)) {
		t.Errorf("heard %v to %v, want %v to %v", u.FirstHeardAt, u.LastHeardAt, t0, t0.Add(10*time.Second))
	}
	if fmt.Sprint(u.Keys) != "[call-started call-state]" {
		t.Errorf("keys carried = %v, want the union, sorted", u.Keys)
	}
	if n := f.count(t, `select count(*) from property`); n != 0 {
		t.Errorf("an unmatched record landed %d property rows; it lands on no owner", n)
	}

	// Bounded per service: the least recently heard evicted.
	var many []storage.UnmatchedRecordWrite
	for i := range storage.UnmatchedBound + 5 {
		many = append(many, heard(fmt.Sprintf("v-%04d", i), 1, t0.Add(time.Duration(i+20)*time.Second)))
	}
	land("b3", many...)
	if n := f.count(t, `select count(*) from unmatched_record where upstream_component_id = $1`, comp.ID); n != storage.UnmatchedBound {
		t.Errorf("%d unmatched records for one service, want the bound %d", n, storage.UnmatchedBound)
	}
	if n := f.count(t, `select count(*) from unmatched_record where value in ('r-9', 'v-0000')`); n != 0 {
		t.Errorf("the least recently heard were not evicted (%d left)", n)
	}

	// Aged out: a row unheard for past the window is not read, and the next
	// write lets it go.
	if _, err := f.conn.Exec(f.ctx, `update unmatched_record set last_heard_at = now() - interval '8 days' where value = 'v-0010'`); err != nil {
		t.Fatalf("age a row: %v", err)
	}
	got, err = f.gw.ListUnmatchedRecords(f.ctx, comp.ID, all, all)
	if err != nil {
		t.Fatalf("list by id: %v", err)
	}
	for _, r := range got {
		if r.Value == "v-0010" {
			t.Error("a row unheard for eight days is still read")
		}
	}
	land("b4", heard("v-new", 1, time.Now().UTC()))
	if n := f.count(t, `select count(*) from unmatched_record where value = 'v-0010'`); n != 0 {
		t.Error("an aged row survived the next write")
	}

	// Scope: a service outside the caller's read is the non-disclosing miss.
	none := scope.Set{}
	if _, err := f.gw.ListUnmatchedRecords(f.ctx, "disp-1", none, none); !errors.Is(err, storage.ErrComponentNotFound) {
		t.Errorf("a service outside read scope: err = %v, want ErrComponentNotFound", err)
	}
}

// TestUnmatchedRecordsNameKeysAcrossARename: an unmatched record keeps the keys its
// samples carried by type id, so renaming a key's type lists it under its
// new name (#1188 makes telemetry types renameable).
func TestUnmatchedRecordsNameKeysAcrossARename(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newWriterFixture(t)
	all := scope.Set{All: true}
	for _, name := range []string{"test-room-id", "room-mood"} {
		if _, err := f.gw.CreatePropertyType(f.ctx, "", storage.PropertyTypeSpec{Name: name, DataType: "string"}); err != nil {
			t.Fatal(err)
		}
	}
	comp, err := f.gw.GetComponent(f.ctx, "disp-1", all)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "k1", Writer: storage.PushWriter(), Unmatched: []storage.UnmatchedRecordWrite{
		{ManagedByID: comp.ID, Key: "test-room-id", Value: "r-1", Count: 1, FirstAt: now, LastAt: now, Keys: []string{"room-mood", "uptime"}},
	}}); err != nil {
		t.Fatal(err)
	}
	// Telemetry types are not renameable through the API yet (#1188); the
	// row's name moves here as that rename will move it, by its uuid.
	if _, err := f.conn.Exec(f.ctx, `update property_type set name = 'room-feeling' where name = 'room-mood'`); err != nil {
		t.Fatalf("rename the key's type: %v", err)
	}
	got, err := f.gw.ListUnmatchedRecords(f.ctx, "disp-1", all, all)
	if err != nil || len(got) != 1 {
		t.Fatalf("unmatched = %+v (%v)", got, err)
	}
	if fmt.Sprint(got[0].Keys) != "[room-feeling uptime]" {
		t.Errorf("keys carried = %v, want the renamed type under its new name beside uptime", got[0].Keys)
	}
}

// TestAnUnmatchedRecordSaysWhichRelationshipWouldMatchIt: matching a record
// makes the relationship its service's driver provides for that key (#3633):
// schedules for a booking service's record id, and manages for a key the driver
// says nothing of, or for a service with no driver.
func TestAnUnmatchedRecordSaysWhichRelationshipWouldMatchIt(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newWriterFixture(t)
	all := scope.Set{All: true}
	for _, k := range []string{"test-room-id", "test-device-id"} {
		if _, err := f.gw.CreatePropertyType(f.ctx, "", storage.PropertyTypeSpec{Name: k, DataType: "string"}); err != nil {
			t.Fatalf("create %s: %v", k, err)
		}
	}
	comp, err := f.gw.GetComponent(f.ctx, "disp-1", all)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(-time.Second)
	record := func(key, value string) storage.UnmatchedRecordWrite {
		return storage.UnmatchedRecordWrite{ManagedByID: comp.ID, Key: key, Value: value, Count: 1, FirstAt: now, LastAt: now}
	}
	types := func() map[string]string {
		t.Helper()
		got, err := f.gw.ListUnmatchedRecords(f.ctx, "disp-1", all, all)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, u := range got {
			out[u.Key] = u.RelationshipType
		}
		return out
	}
	if _, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "t1", Writer: storage.PushWriter(), Unmatched: []storage.UnmatchedRecordWrite{
		record("test-room-id", "r-1"), record("test-device-id", "d-1")}}); err != nil {
		t.Fatal(err)
	}
	if got := types(); got["test-room-id"] != "manages" || got["test-device-id"] != "manages" {
		t.Errorf("with no driver = %v, want manages for both", got)
	}
	spec := `{"version": 1, "provides": [{"type": "schedules", "instances": "records", "for": "system", "record_key": {"key": "test-room-id", "unique": true}}]}`
	if _, err := f.gw.CreateDriver(f.ctx, "", storage.Driver{Name: "bookings", Label: "Bookings", Version: "1.0.0", Spec: []byte(spec)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.conn.Exec(f.ctx, `update product set driver_id = (select id from driver where name = 'bookings') where id = (select product_id from component where name = 'disp-1')`); err != nil {
		t.Fatal(err)
	}
	if got := types(); got["test-room-id"] != "schedules" || got["test-device-id"] != "manages" {
		t.Errorf("with a booking driver = %v, want schedules for the room id and manages for the other", got)
	}
}
