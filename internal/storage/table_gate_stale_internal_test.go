package storage

import (
	"testing"
	"time"
)

func TestGateStaleSince(t *testing.T) {
	t.Parallel()
	readAt := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	at := func(m int) *time.Time { x := readAt.Add(time.Duration(m) * time.Minute); return &x }
	cases := []struct {
		name      string
		stored    *time.Time
		rejection string
		want      *time.Time
	}{
		{"no gate, no failure", nil, "", nil},
		{"an open gate", nil, "none", nil},
		{"unreachable after the read", nil, "unreachable 2026-12-02T10:05:00Z probe", at(5)},
		{"a gate older than the read is stale from the read", nil, "unreachable 2026-12-02T09:50:00Z probe", at(0)},
		{"the earliest of several reasons", nil, "disrupted 2026-12-02T10:08:00Z cmd;unreachable 2026-12-02T10:05:00Z probe", at(5)},
		{"a stored failure earlier than the gate wins", at(2), "unreachable 2026-12-02T10:05:00Z probe", at(2)},
		{"a gate earlier than the stored failure wins", at(9), "unreachable 2026-12-02T10:05:00Z probe", at(5)},
		{"a stored failure and an open gate", at(2), "none", at(2)},
		{"a refusal alone says no instant", nil, "authenticated auth 9f86d081", nil},
		{"a refusal beside a reason", nil, "authenticated auth 9f86d081;unreachable 2026-12-02T10:05:00Z probe", at(5)},
	}
	for _, c := range cases {
		got := gateStaleSince(c.stored, readAt, c.rejection)
		switch {
		case got == nil && c.want == nil:
		case got == nil || c.want == nil || !got.Equal(*c.want):
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
