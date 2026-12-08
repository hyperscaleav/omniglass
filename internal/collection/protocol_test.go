package collection

import (
	"strings"
	"testing"
)

func TestProtocolRefusal(t *testing.T) {
	if r := ProtocolRefusal(ProtocolVersion); r != "" {
		t.Errorf("the server's own protocol is refused: %s", r)
	}
	r := ProtocolRefusal(99)
	for _, want := range []string{"99", "1", "upgrade"} {
		if !strings.Contains(r, want) {
			t.Errorf("refusal %q does not say %q", r, want)
		}
	}
	if ProtocolRefusal(-1) == "" {
		t.Error("a number that did not parse is accepted")
	}
}

// A header or heartbeat with no number is an outpost from before there was one.
func TestAnOutpostThatSendsNoProtocolIsTheFirst(t *testing.T) {
	if got := ParseProtocolHeader(""); got != 1 {
		t.Errorf("no header = %d, want 1", got)
	}
	if got := ParseProtocolHeader("2"); got != 2 {
		t.Errorf(`"2" = %d, want 2`, got)
	}
	if got := ParseProtocolHeader("two"); got != -1 {
		t.Errorf(`"two" = %d, want -1`, got)
	}
	version, protocol := DecodeHeartbeat([]byte(`{"outpost":"edge","at":"2026-12-08T00:00:00Z"}`))
	if version != "" || protocol != 1 {
		t.Errorf("old heartbeat = %q, %d; want empty, 1", version, protocol)
	}
}

// What an outpost says about itself is stored and shown, so it is bounded.
func TestAHeartbeatsVersionIsBounded(t *testing.T) {
	version, protocol := DecodeHeartbeat([]byte(`{"version":"v1.2.3","protocol":1}`))
	if version != "v1.2.3" || protocol != 1 {
		t.Errorf("= %q, %d", version, protocol)
	}
	long, _ := DecodeHeartbeat([]byte(`{"version":"` + strings.Repeat("x", 500) + `"}`))
	if len(long) != maxVersionLength {
		t.Errorf("a long version kept %d bytes", len(long))
	}
	if v, _ := DecodeHeartbeat([]byte(`{"version":"v1\u0000\n"}`)); v != "v1" {
		t.Errorf("control characters kept: %q", v)
	}
	if v, p := DecodeHeartbeat([]byte("{not json")); v != "" || p != 1 {
		t.Errorf("an unreadable heartbeat = %q, %d; it is still a sign of life", v, p)
	}
}
