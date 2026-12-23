package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/embeddedpg"
)

// maven serves one jar at the path Maven Central would, and counts the asks.
func maven(t *testing.T, payload string) (base string, art embeddedpg.Artifact, hits *int) {
	t.Helper()
	var jar bytes.Buffer
	z := zip.NewWriter(&jar)
	w, err := z.Create("postgres-test.txz")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(jar.Bytes())
	hits = new(int)
	mux := http.NewServeMux()
	mux.HandleFunc("/embedded-postgres-binaries-test-arch/1.2.3/embedded-postgres-binaries-test-arch-1.2.3.jar",
		func(w http.ResponseWriter, _ *http.Request) { *hits++; _, _ = w.Write(jar.Bytes()) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL, embeddedpg.Artifact{Classifier: "test-arch", SHA256: hex.EncodeToString(sum[:])}, hits
}

func TestFetchWritesThePinnedBuildOnceAndDropsOlderOnes(t *testing.T) {
	base, art, hits := maven(t, "postgres")
	dir := t.TempDir()
	older := filepath.Join(dir, embeddedpg.BundleName("1.2.2"))
	if err := os.WriteFile(older, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := fetch(context.Background(), []string{base}, "1.2.3", art, dir); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, embeddedpg.BundleName("1.2.3"))); err != nil || string(b) != "postgres" {
		t.Errorf("the build on disk is %q (%v)", b, err)
	}
	if _, err := os.Stat(older); !os.IsNotExist(err) {
		t.Error("an older build is still there, so the binary would carry both")
	}
	if *hits != 1 {
		t.Errorf("downloaded %d times, want once", *hits)
	}
}

func TestFetchRefusesABuildThatIsNotThePinnedOne(t *testing.T) {
	base, art, _ := maven(t, "postgres")
	art.SHA256 = strings.Repeat("0", 64)
	dir := t.TempDir()
	if _, err := fetch(context.Background(), []string{base}, "1.2.3", art, dir); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("fetch = %v, want a refusal", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("a refused download left %v", left)
	}
}

func TestFetchSaysABuildIsNotPublished(t *testing.T) {
	base, art, _ := maven(t, "postgres")
	if _, err := fetch(context.Background(), []string{base}, "9.9.9", art, t.TempDir()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("fetch = %v, want the 404", err)
	}
}

// Maven Central turns a busy build machine's address away for a while (429).
// The pinned hash makes any other copy as good, so the next source is asked.
func TestFetchAsksTheNextSourceWhenOneTurnsItAway(t *testing.T) {
	busy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(busy.Close)
	base, art, _ := maven(t, "postgres")
	if wrote, err := fetch(context.Background(), []string{busy.URL, base}, "1.2.3", art, t.TempDir()); err != nil || !wrote {
		t.Fatalf("fetch = %v, %v, want the second source's build", wrote, err)
	}
}
