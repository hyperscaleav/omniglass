// Command pgfetch downloads the Postgres builds that Omniglass bundles
// (internal/embeddedpg) and puts them where go:embed finds them. The version
// and the hash of every build are pinned in embeddedpg's postgres_version.go;
// a download that does not match its hash is refused and nothing is written.
// It runs at build time only: a built omniglass never downloads anything.
//
//	go generate ./internal/embeddedpg                          this machine's build
//	go run ./cmd/pgfetch -all -dir internal/embeddedpg/bundle  every platform's, for a release
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/embeddedpg"
)

// sources are where the builds are published: Maven Central, and Google's copy
// of it for when Central turns this address away for asking too often, which it
// does to shared CI machines. The pinned hash decides what is accepted, so it
// does not matter which one answers.
var sources = []string{
	"https://repo1.maven.org/maven2/io/zonky/test/postgres",
	"https://maven-central.storage.googleapis.com/maven2/io/zonky/test/postgres",
}

func main() {
	all := flag.Bool("all", false, "fetch every platform's build, not only this machine's")
	dir := flag.String("dir", "bundle", "the folder embeddedpg embeds the builds from")
	flag.Parse()

	platforms := []string{runtime.GOOS + "/" + runtime.GOARCH}
	if *all {
		platforms = platforms[:0]
		for p := range embeddedpg.Artifacts {
			platforms = append(platforms, p)
		}
		slices.Sort(platforms)
	}
	for _, p := range platforms {
		art, ok := embeddedpg.Artifacts[p]
		if !ok {
			// Not a failure: the binary still builds and runs with a DSN set.
			fmt.Printf("pgfetch: no Postgres build exists for %s, nothing to fetch\n", p)
			continue
		}
		wrote, err := fetch(context.Background(), sources, embeddedpg.PostgresVersion, art, filepath.Join(*dir, strings.ReplaceAll(p, "/", "_")))
		if err != nil {
			fmt.Fprintf(os.Stderr, "pgfetch: %s: %v\n", p, err)
			os.Exit(1)
		}
		if wrote {
			fmt.Printf("pgfetch: Postgres %s for %s\n", embeddedpg.PostgresVersion, p)
		}
	}
}

// fetch puts one build's .txz into dir, unless it is there already, and
// removes builds of other versions, which would otherwise be embedded too.
func fetch(ctx context.Context, bases []string, version string, art embeddedpg.Artifact, dir string) (wrote bool, err error) {
	dst := filepath.Join(dir, embeddedpg.BundleName(version))
	old, err := filepath.Glob(filepath.Join(dir, "*.txz"))
	if err != nil {
		return false, err
	}
	have := false
	for _, f := range old {
		if f == dst {
			have = true
		} else if err := os.Remove(f); err != nil {
			return false, err
		}
	}
	if have {
		return false, nil
	}

	name := "embedded-postgres-binaries-" + art.Classifier
	jar, url, err := download(ctx, bases, fmt.Sprintf("/%s/%s/%s-%s.jar", name, version, name, version))
	if err != nil {
		return false, err
	}
	if got := sha256.Sum256(jar); hex.EncodeToString(got[:]) != art.SHA256 {
		return false, fmt.Errorf("%s has SHA-256 %x, but the pin is %s: refused", url, got, art.SHA256)
	}
	txz, err := extract(jar)
	if err != nil {
		return false, fmt.Errorf("%s: %w", url, err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	tmp := dst + ".partial"
	if err := os.WriteFile(tmp, txz, 0o644); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, dst)
}

// download reads the file at path from the first of bases that serves it, and
// says which. It goes round them all again when a server or the network failed;
// when every one says the file is not there, that is final.
func download(ctx context.Context, bases []string, path string) (body []byte, url string, err error) {
	for try := range 4 {
		if try > 0 {
			select {
			case <-ctx.Done():
				return nil, "", ctx.Err()
			case <-time.After(time.Duration(try) * 5 * time.Second):
			}
		}
		var failed []error
		again := false
		for _, base := range bases {
			body, retry, err := get(ctx, base+path)
			if err == nil {
				return body, base + path, nil
			}
			failed = append(failed, err)
			again = again || retry
		}
		err = errors.Join(failed...)
		if !again {
			break
		}
	}
	return nil, "", err
}

func get(ctx context.Context, url string) (body []byte, retry bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, true, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	body, err = io.ReadAll(resp.Body)
	return body, true, err
}

// extract returns the one .txz in the jar.
func extract(jar []byte) ([]byte, error) {
	z, err := zip.NewReader(bytes.NewReader(jar), int64(len(jar)))
	if err != nil {
		return nil, err
	}
	for _, f := range z.File {
		if path.Ext(f.Name) != ".txz" {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return io.ReadAll(r)
	}
	return nil, errors.New("no .txz inside")
}
