package scripts

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The browser image the lab runs Playwright in must match the Playwright the web
// package installs, or every browser test fails to find its browser (#3828). So
// scripts/playwright-image.sh reads the version from the lockfile, and no script
// names a playwright image tag by hand.

func TestPlaywrightImageComesFromTheLockfile(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "pnpm-lock.yaml")
	body := "importers:\n\n  .:\n    devDependencies:\n      '@playwright/test':\n        specifier: ^1.66.0\n        version: 1.66.1\n      vite:\n        specifier: ^8.4.3\n        version: 8.4.4\n"
	if err := os.WriteFile(lock, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runScript(t, "playwright-image.sh", lock)
	if err != nil || strings.TrimSpace(out) != "mcr.microsoft.com/playwright:v1.66.1-jammy" {
		t.Fatalf("image from a lockfile resolving 1.66.1: %q %v", out, err)
	}
}

func TestPlaywrightImageRefusesALockfileWithoutPlaywright(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "pnpm-lock.yaml")
	if err := os.WriteFile(lock, []byte("importers:\n\n  .:\n    devDependencies:\n      vite:\n        version: 8.4.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runScript(t, "playwright-image.sh", lock); err == nil {
		t.Fatalf("no @playwright/test in the lockfile, yet an image: %q", out)
	}
}

func TestPlaywrightImageMatchesTheWebLockfile(t *testing.T) {
	out, err := runScript(t, "playwright-image.sh")
	if err != nil {
		t.Fatalf("playwright-image.sh: %v: %s", err, out)
	}
	lock, err := os.ReadFile(filepath.Join("..", "web", "pnpm-lock.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^  '@playwright/test@([0-9.]+)':`).FindSubmatch(lock)
	if m == nil {
		t.Fatal("web/pnpm-lock.yaml resolves no @playwright/test")
	}
	if want := "mcr.microsoft.com/playwright:v" + string(m[1]) + "-jammy"; strings.TrimSpace(out) != want {
		t.Fatalf("image %q, but the lockfile resolves %s", strings.TrimSpace(out), m[1])
	}
}

func TestNoScriptNamesAPlaywrightImageByHand(t *testing.T) {
	out, err := exec.Command("git", "-C", "..", "grep", "-nE", `playwright:v[0-9]`, "--", ".", ":!*.md", ":!*.mdx", ":!scripts/playwright_image_test.go", ":!web/pnpm-lock.yaml").CombinedOutput()
	if err == nil {
		t.Fatalf("a playwright image tag is written by hand; take it from scripts/playwright-image.sh:\n%s", out)
	}
	// git grep exits 1 for no match; anything else means it did not search.
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("git grep could not search the tree: %v: %s", err, out)
	}
}
