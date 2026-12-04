package redact_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/redact"
)

// A kept identifier survives a secret that is a word strictly inside it; the same value
// outside the identifier is masked, and a secret that equals, contains or overlaps the
// identifier is masked whole.
func TestSecretsKeepingLeavesAnIdentifierWhole(t *testing.T) {
	t.Parallel()
	mask := redact.Mask
	keep := []string{"kestrel-gaze-api"}
	cases := []struct{ name, text, secret, want string }{
		{"inside the identifier", "driver poll kestrel-gaze-api/camera: bad", "kestrel", "driver poll kestrel-gaze-api/camera: bad"},
		{"inside and outside", "kestrel-gaze-api said pw=kestrel", "kestrel", "kestrel-gaze-api said pw=" + mask},
		{"upper-cased echo outside", "KESTREL-GAZE-API: KESTREL", "kestrel", "KESTREL-GAZE-API: " + mask},
		{"secret contains the identifier", "x kestrel-gaze-api-9 y", "kestrel-gaze-api-9", "x " + mask + " y"},
		{"secret overlaps the identifier", "x kestrel-gaze-apiXYZ y", "gaze-apiXYZ", "x kestrel-" + mask + " y"},
		{"secret is the whole identifier", "poll kestrel-gaze-api/camera: bad", "kestrel-gaze-api", "poll " + mask + "/camera: bad"},
		{"encoded form outside", "kestrel-gaze-api a2VzdHJlbA", "kestrel", "kestrel-gaze-api " + mask},
	}
	for _, c := range cases {
		if got := redact.SecretsKeeping(c.text, keep, c.secret); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	if got, want := redact.SecretsKeeping("kestrel-gaze-api", nil, "kestrel"), mask+"-gaze-api"; got != want {
		t.Errorf("no keep list: got %q, want %q", got, want)
	}
}
