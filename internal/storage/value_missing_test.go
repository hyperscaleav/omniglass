package storage

import (
	"testing"
	"time"
)

func TestMissingReadings(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	ages := []ValueAge{
		{ComponentID: "c1", Key: "uptime", Last: now.Add(-10 * time.Second), Every: 30 * time.Second},
		{ComponentID: "c1", Key: "fan-speed", Instance: "2", Last: now.Add(-5 * time.Minute), Every: 30 * time.Second},
	}
	got := MissingReadings(ages, now, 3)
	if len(got) != 2 {
		t.Fatalf("got %d readings, want 2", len(got))
	}
	if got[0].Instance != "uptime" || got[0].Value != 0 {
		t.Errorf("a fresh value reads 0 on its key, got %+v", got[0])
	}
	if got[1].Instance != "fan-speed[2]" || got[1].Value != 1 {
		t.Errorf("an overdue instance reads 1 on key[instance], got %+v", got[1])
	}
	if got[1].Key != "value-missing" || !got[1].TS.Equal(now) {
		t.Errorf("reading is %+v", got[1])
	}
}
