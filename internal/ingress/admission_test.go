package ingress_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/ingress"
)

// An admission bounds a public route (#3235): each client address its own
// burst, every address together a shared ceiling, the address's own bucket
// charged first so one address's refused flood never spends the shared one.
func TestAnAdmissionHoldsEachAddressAndTheCeiling(t *testing.T) {
	a := ingress.NewAdmission(1.0/60, 3, 1, 5, 100)
	for i := range 3 {
		if ok, _ := a.Admit("203.0.113.7", now); !ok {
			t.Fatalf("call %d of one address's burst refused", i+1)
		}
	}
	for range 10 {
		if ok, wait := a.Admit("203.0.113.7", now); ok || wait <= 0 {
			t.Fatalf("past one address's burst = %v (wait %v), want refused with a wait", ok, wait)
		}
	}
	// The refused flood spent nothing shared: two remain under the ceiling.
	for i := range 2 {
		if ok, _ := a.Admit(fmt.Sprintf("198.51.100.%d", i+1), now); !ok {
			t.Fatalf("another address under the ceiling (%d) refused", i+1)
		}
	}
	if ok, wait := a.Admit("192.0.2.200", now); ok || wait <= 0 {
		t.Fatalf("a fresh address past the shared ceiling = %v (wait %v), want refused with a wait", ok, wait)
	}
	if ok, _ := a.Admit("192.0.2.200", now.Add(time.Second)); !ok {
		t.Fatal("the ceiling did not refill at its rate")
	}
}

// An IPv6 caller is one address per /64, the block a single host or site is
// handed, so rotating through a prefix is one bucket; IPv4 and an address
// that does not parse are keyed as given.
func TestAnAdmissionKeysIPv6ByItsSlash64(t *testing.T) {
	a := ingress.NewAdmission(1.0/60, 2, 100, 100, 100)
	for i := range 2 {
		if ok, _ := a.Admit(fmt.Sprintf("2001:db8:1:2::%x", i+1), now); !ok {
			t.Fatalf("call %d from the /64 refused", i+1)
		}
	}
	if ok, _ := a.Admit("2001:db8:1:2:ffff::9", now); ok {
		t.Error("a third address in the same /64 was admitted past the /64's burst")
	}
	if ok, _ := a.Admit("2001:db8:1:3::1", now); !ok {
		t.Error("another /64 was refused")
	}
	if ok, _ := a.Admit("::ffff:203.0.113.9", now); !ok {
		t.Error("an IPv4-mapped address was refused")
	}
	for _, k := range []struct{ in, want string }{
		{"2001:db8:1:2::1", "2001:db8:1:2::/64"},
		{"203.0.113.9", "203.0.113.9"},
		{"::ffff:203.0.113.9", "203.0.113.9"},
		{"", ""},
		{"not-an-address", "not-an-address"},
	} {
		if got := ingress.AddressKey(k.in); got != k.want {
			t.Errorf("AddressKey(%q) = %q, want %q", k.in, got, k.want)
		}
	}
}
