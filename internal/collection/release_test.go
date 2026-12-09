package collection

import (
	"strings"
	"testing"
)

// Before 1.0 an outpost gets work only from a server on its own release (#3403).
func TestReleaseRefusal(t *testing.T) {
	if r := ReleaseRefusal("v0.2.0", "v0.2.0"); r != "" {
		t.Errorf("the same release is refused: %s", r)
	}
	// The release image says v0.2.0 and the downloaded binary 0.2.0: one release.
	for _, pair := range [][2]string{{"v0.2.0", "0.2.0"}, {"0.2.0", "v0.2.0"}} {
		if r := ReleaseRefusal(pair[0], pair[1]); r != "" {
			t.Errorf("server %s, outpost %s refused: %s", pair[0], pair[1], r)
		}
	}
	for _, outpost := range []string{"v0.1.0", "v0.2.1", ""} {
		r := ReleaseRefusal("v0.2.0", outpost)
		if !strings.Contains(r, "update the outpost to v0.2.0") {
			t.Errorf("outpost %q: refusal %q does not say what to upgrade to", outpost, r)
		}
		if outpost != "" && !strings.Contains(r, outpost) {
			t.Errorf("refusal %q does not name %s", r, outpost)
		}
	}
	// A server that was given no release (a test's) checks nothing.
	if r := ReleaseRefusal("", "v0.1.0"); r != "" {
		t.Errorf("a server with no release refused: %s", r)
	}
}

// What an outpost says about itself is stored and shown, so it is bounded. A
// heartbeat that says nothing, or cannot be read, is still a sign of life.
func TestDecodeHeartbeatRelease(t *testing.T) {
	for in, want := range map[string]string{
		`{"version":"v1.2.3"}`:     "v1.2.3",
		`{"outpost":"edge"}`:       "",
		`{"version":"v1\u0000\n"}`: "v1",
		"{not json":                "",
	} {
		if got := DecodeHeartbeat([]byte(in)); got != want {
			t.Errorf("DecodeHeartbeat(%s) = %q, want %q", in, got, want)
		}
	}
	if got := CleanRelease(strings.Repeat("x", 500)); len(got) != maxReleaseLength {
		t.Errorf("a long release kept %d bytes", len(got))
	}
}

// The refusal says what happens until the outpost is upgraded, not only that
// the releases differ.
func TestReleaseRefusalSaysWhatHappens(t *testing.T) {
	r := ReleaseRefusal("v0.2.0", "v0.1.0")
	if !strings.Contains(r, "none of its data is saved") {
		t.Errorf("refusal %q does not say its data is not saved", r)
	}
}

// A tagged release has a page to download it from; a development build has none.
func TestReleaseURL(t *testing.T) {
	for in, want := range map[string]string{
		"v0.2.0":        "https://github.com/hyperscaleav/omniglass/releases/tag/v0.2.0",
		"0.2.0":         "https://github.com/hyperscaleav/omniglass/releases/tag/v0.2.0",
		"v1.10.3-rc.1":  "https://github.com/hyperscaleav/omniglass/releases/tag/v1.10.3-rc.1",
		"5e65a1ca8":     "",
		"0.2.0-dirty x": "",
		"":              "",
	} {
		if got := ReleaseURL(in); got != want {
			t.Errorf("ReleaseURL(%q) = %q, want %q", in, got, want)
		}
	}
}
