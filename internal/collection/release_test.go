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
	for _, outpost := range []string{"v0.1.0", "v0.3.0", ""} {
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
	if !strings.Contains(r, "the outpost holds it") {
		t.Errorf("refusal %q does not say the outpost holds its data", r)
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

// Before 1.0 two releases work together when their major and minor match: a
// patch changes no message (#3403). A development build matches only itself.
func TestReleasesCompatible(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		server, outpost string
		want            bool
	}{
		{"v0.2.0", "v0.2.0", true},
		{"v0.2.0", "0.2.0", true},
		{"v0.2.0", "v0.2.7", true},
		{"v0.2.3", "v0.2.0-rc.1", true},
		{"v0.2.0", "v0.1.9", false},
		{"v0.2.0", "v0.3.0", false},
		{"v1.2.0", "v2.2.0", false},
		{"5e65a1ca8", "5e65a1ca8", true},
		{"5e65a1ca8", "a76353a5a", false},
		{"v0.2.0", "5e65a1ca8", false},
		{"v0.2.0", "", false},
		{"", "v0.1.0", true},
	} {
		if got := Compatible(c.server, c.outpost); got != c.want {
			t.Errorf("Compatible(%q, %q) = %v, want %v", c.server, c.outpost, got, c.want)
		}
	}
	if r := ReleaseRefusal("v0.2.0", "v0.2.9"); r != "" {
		t.Errorf("a patch apart is refused: %s", r)
	}
}

// A patch difference still works, but is worth a warning: ReleaseDiffers says
// so only for two versions that work together and are not the same (#3403).
func TestReleaseDiffersOnlyByPatch(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		server, outpost string
		want            bool
	}{
		{"v0.2.1", "v0.2.0", true},
		{"v0.2.0", "0.2.3", true},
		{"v0.2.0", "v0.2.0", false},
		{"v0.2.0", "0.2.0", false},
		{"v0.2.0", "v0.1.0", false}, // not compatible: a refusal, not a warning
		{"v0.2.0", "", false},
		{"", "v0.2.0", false},
		{"5e65a1ca8", "5e65a1ca8", false},
	} {
		if got := ReleaseDiffers(c.server, c.outpost); got != c.want {
			t.Errorf("ReleaseDiffers(%q, %q) = %v, want %v", c.server, c.outpost, got, c.want)
		}
	}
}
