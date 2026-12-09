package collection

import (
	"errors"
	"testing"
	"time"
)

func TestAckResultReadsEachWord(t *testing.T) {
	for _, c := range []struct {
		body string
		want error
	}{
		{AckOK, nil},
		{" ok\n", nil},
		{AckBusy, ErrAckBusy},
		{AckRetry, ErrAckRetry},
		{AckRefused, ErrAckRefused},
		{AckPaused, ErrAckPaused},
		{"", ErrAckRetry},
		{"a word from a newer server", ErrAckRetry},
	} {
		if got := AckResult([]byte(c.body)); !errors.Is(got, c.want) {
			t.Errorf("AckResult(%q) = %v, want %v", c.body, got, c.want)
		}
	}
}

func TestIsAckWordKnowsOnlyTheAckWords(t *testing.T) {
	for body, want := range map[string]bool{
		AckOK: true, AckBusy: true, AckRetry: true, AckRefused: true, AckPaused: true, " ok\n": true,
		"": false, `{"stream":"OG_TELEMETRY","seq":1}`: false, "OK": false, "a word from a newer server": false,
	} {
		if got := IsAckWord([]byte(body)); got != want {
			t.Errorf("IsAckWord(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestAckBackoffGrowsToItsCapAndJitters(t *testing.T) {
	prev := time.Duration(0)
	for attempt := 1; attempt <= 12; attempt++ {
		lo, hi := AckBackoff(attempt, 0), AckBackoff(attempt, 0.999999)
		if lo >= hi {
			t.Fatalf("attempt %d: no jitter, %v to %v", attempt, lo, hi)
		}
		if hi > ackBackoffCap {
			t.Fatalf("attempt %d: %v past the cap %v", attempt, hi, ackBackoffCap)
		}
		if lo < prev/2 {
			t.Fatalf("attempt %d: floor %v fell under the last attempt's", attempt, lo)
		}
		prev = lo
	}
	if got := AckBackoff(1, 0); got != ackBackoffBase/2 {
		t.Fatalf("first retry floor = %v, want %v", got, ackBackoffBase/2)
	}
	if got := AckBackoff(1000, 0.5); got < ackBackoffCap/2 || got > ackBackoffCap {
		t.Fatalf("a huge attempt = %v, want held within the cap", got)
	}
}
