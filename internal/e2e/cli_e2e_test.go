package e2e

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestCLIEndToEnd drives the generated CLI as an operator would: it builds the
// real binary, bootstraps an owner with the hand-written command (proving the
// hand-written and generated commands coexist on one root), runs the server, and
// then exercises the generated location commands against it, asserting the
// user-observable output and exit codes. Skipped under -short.
func TestCLIEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("cli e2e: skipped under -short (Postgres testcontainer + go build)")
	}
	ctx := context.Background()
	root := repoRoot(t)

	binPath := filepath.Join(t.TempDir(), "omniglass")
	build := exec.CommandContext(ctx, "go", "build", "-o", binPath, "./cmd/omniglass")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	dsn := storagetest.NewDSN(t)
	// OMNIGLASS_DATA_DIR keeps the server's fallback encryption key in a temp dir
	// rather than this package's working directory under `go test`.
	dbEnv := append(os.Environ(), "OMNIGLASS_DSN="+dsn, "OMNIGLASS_DATA_DIR="+t.TempDir())

	// Hand-written command: bootstrap the owner (with a password, so the generated
	// change-password command has a current secret to verify) and capture its token.
	bootOut, code := runCLI(t, root, binPath, dbEnv)("bootstrap", "root", "--password", "init-secret-pw")
	if code != 0 {
		t.Fatalf("bootstrap exit %d:\n%s", code, bootOut)
	}
	tok := regexp.MustCompile(`ogp_[A-Za-z0-9_\-]+`).FindString(bootOut)
	if tok == "" {
		t.Fatalf("no bearer token in bootstrap output:\n%s", bootOut)
	}

	// Run the server against the same DB.
	server := startServer(t, binPath, dbEnv...).URL

	// Generated commands run against the live server with the connection flags.
	base := []string{"--server", server, "--token", tok}
	cli := func(args ...string) (string, int) {
		return runCLI(t, root, binPath, os.Environ())(append(base, args...)...)
	}

	// The token only in the environment, as a script exports it (#979): a
	// generated command still authenticates with it, read at run time, and no
	// help the binary prints carries it, while each names where it is read from.
	envCLI := runCLI(t, root, binPath, append(os.Environ(), "OMNIGLASS_SERVER="+server, "OMNIGLASS_TOKEN="+tok))
	if out, code := envCLI("auth", "me"); code != 0 || !strings.Contains(out, `"username": "root"`) {
		t.Fatalf("auth me with the token in the environment exit %d:\n%s", code, out)
	}
	for _, args := range [][]string{{"--help"}, {"auth", "me", "--help"}, {"help", "location", "list"}} {
		out, code := envCLI(args...)
		if strings.Contains(out, tok) {
			t.Fatalf("omniglass %s printed the bearer token from the environment", strings.Join(args, " "))
		}
		if code != 0 || !strings.Contains(out, "$OMNIGLASS_TOKEN") {
			t.Fatalf("omniglass %s exit %d, or it does not name $OMNIGLASS_TOKEN:\n%s", strings.Join(args, " "), code, out)
		}
	}

	// Create, then it appears in the scoped list, and a targeted get returns it.
	if out, code := cli("location", "create", "--name", "hq", "--location-type", "campus"); code != 0 || !strings.Contains(out, `"name": "hq"`) {
		t.Fatalf("location create exit %d:\n%s", code, out)
	}
	if out, code := cli("location", "list"); code != 0 || !strings.Contains(out, `"name": "hq"`) {
		t.Fatalf("location list exit %d:\n%s", code, out)
	}
	if out, code := cli("location", "get", "hq"); code != 0 || !strings.Contains(out, `"location_type": "campus"`) {
		t.Fatalf("location get exit %d:\n%s", code, out)
	}

	// A missing location is a non-zero exit (the 404 surfaces as a failure).
	if out, code := cli("location", "get", "nope"); code == 0 {
		t.Fatalf("location get nope should fail, got exit 0:\n%s", out)
	}

	// auth me (hand-written-style data command, here generated) shows the owner.
	if out, code := cli("auth", "me"); code != 0 || !strings.Contains(out, `"username": "root"`) {
		t.Fatalf("auth me exit %d:\n%s", code, out)
	}

	// Self-service profile edit: the generated command updates the owner's own
	// label (email is admin-only), and auth me reflects it.
	if out, code := cli("auth", "update-profile", "--label", "Root Admin"); code != 0 || !strings.Contains(out, `"label": "Root Admin"`) {
		t.Fatalf("auth update-profile exit %d:\n%s", code, out)
	}
	if out, code := cli("auth", "me"); code != 0 || !strings.Contains(out, `"label": "Root Admin"`) {
		t.Fatalf("auth me after update exit %d:\n%s", code, out)
	}

	// Self-service change-password: the right current secret rotates it (exit 0), a
	// wrong one is refused (the 403 surfaces as a non-zero exit).
	if out, code := cli("auth", "change-password", "--current-password", "init-secret-pw", "--new-password", "rotated-secret-pw"); code != 0 {
		t.Fatalf("auth change-password exit %d:\n%s", code, out)
	}
	if out, code := cli("auth", "change-password", "--current-password", "wrong-secret", "--new-password", "another-secret-pw"); code == 0 {
		t.Fatalf("change-password with a wrong current should fail, got exit 0:\n%s", out)
	}

	// Admin user directory: the owner lists itself, creates a human, and the
	// new human then appears in the directory.
	if out, code := cli("user", "list"); code != 0 || !strings.Contains(out, `"username": "root"`) {
		t.Fatalf("user list exit %d:\n%s", code, out)
	}
	if out, code := cli("user", "create", "--username", "charlie", "--password", "orange-boat-42x"); code != 0 || !strings.Contains(out, `"username": "charlie"`) {
		t.Fatalf("user create exit %d:\n%s", code, out)
	}
	createOut, code := cli("user", "create", "--username", "dana", "--password", "orange-boat-42x")
	if code != 0 || !strings.Contains(createOut, `"username": "dana"`) {
		t.Fatalf("user create dana exit %d:\n%s", code, createOut)
	}
	if out, code := cli("user", "list"); code != 0 || !strings.Contains(out, `"username": "charlie"`) {
		t.Fatalf("user list after create exit %d:\n%s", code, out)
	}

	// AIP :verb custom methods must substitute the {id} path param (regression for
	// the generator leaving it literal). Reset dana's password, then archive dana,
	// and confirm dana disappears from the default (active-only) directory.
	danaID := regexp.MustCompile(`"id":\s*"([^"]+)"`).FindStringSubmatch(createOut)
	if danaID == nil {
		t.Fatalf("no id in user create output:\n%s", createOut)
	}
	if out, code := cli("user", "resetPassword", danaID[1], "--password", "purple-goat-91z"); code != 0 {
		t.Fatalf("user resetPassword exit %d (id must substitute, not 404):\n%s", code, out)
	}
	if out, code := cli("user", "archive", danaID[1]); code != 0 {
		t.Fatalf("user archive exit %d (id must substitute, not 404):\n%s", code, out)
	}
	if out, code := cli("user", "list"); code != 0 || strings.Contains(out, `"username": "dana"`) {
		t.Fatalf("user list after archive should hide dana, exit %d:\n%s", code, out)
	}

	// healthz needs no token.
	if out, code := runCLI(t, root, binPath, os.Environ())("--server", server, "healthz"); code != 0 || !strings.Contains(out, `"status": "ok"`) {
		t.Fatalf("healthz exit %d:\n%s", code, out)
	}

	// A power relationship (#3634): the generated commands make one from a PDU's
	// outlet to a codec, list it from the codec's side, and end it.
	// The test mints its own product rather than borrow a seeded SKU.
	if out, code := cli("product", "create", "--name", "cli-box", "--label", "CLI box",
		"--kind", "device", "--component-type", "generic-device"); code != 0 {
		t.Fatalf("product create exit %d:\n%s", code, out)
	}
	for _, name := range []string{"pdu-1", "codec-1"} {
		if out, code := cli("component", "create", "--name", name, "--product", "cli-box"); code != 0 {
			t.Fatalf("component create %s exit %d:\n%s", name, code, out)
		}
	}
	power := func(args ...string) (string, int) {
		return cli(append([]string{"relationship", "create", "--type", "power", "--upstream", "pdu-1", "--downstream-kind", "component", "--downstream", "codec-1"}, args...)...)
	}
	out, code := power("--upstream-instance", "3")
	var made struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &made); code != 0 || err != nil || made.ID == "" || !strings.Contains(out, `"upstream_instance": "3"`) {
		t.Fatalf("relationship create exit %d:\n%s", code, out)
	}
	if out, code := power(); code == 0 {
		t.Fatalf("power from no outlet should fail, got exit 0:\n%s", out)
	}
	if out, code := cli("component", "relationship", "list", "codec-1"); code != 0 || !strings.Contains(out, `"upstream": "pdu-1"`) {
		t.Fatalf("component relationship list exit %d:\n%s", code, out)
	}
	if out, code := cli("relationship", "delete", made.ID); code != 0 {
		t.Fatalf("relationship delete exit %d:\n%s", code, out)
	}
	if out, code := cli("component", "relationship", "list", "codec-1"); code != 0 || strings.Contains(out, `"upstream": "pdu-1"`) {
		t.Fatalf("component relationship list after the end exit %d:\n%s", code, out)
	}
	if out, code := cli("component", "dependency", "list", "codec-1"); code == 0 {
		t.Fatalf("the retired component dependency command still answers:\n%s", out)
	}

	// Delete the leaf, then it is gone (a second get fails).
	if _, code := cli("location", "delete", "hq"); code != 0 {
		t.Fatalf("location delete should succeed")
	}
	if _, code := cli("location", "get", "hq"); code == 0 {
		t.Fatalf("location get after delete should fail")
	}

	// Generated help carries the operation summary and example.
	help, code := cli("location", "get", "--help")
	if code != 0 {
		t.Fatalf("help exit %d", code)
	}
	// cobra renders Long (the operation description) plus the generated example.
	if !strings.Contains(help, "Fetches a location") || !strings.Contains(help, "Examples:") ||
		!strings.Contains(help, "omniglass location get") {
		t.Errorf("help missing description/example:\n%s", help)
	}
}

// runCLI returns a runner that executes the binary with the given environment
// and returns combined stdout+stderr and the process exit code.
func runCLI(t *testing.T, dir, bin string, env []string) func(args ...string) (string, int) {
	return func(args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir = dir
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		code := 0
		if err != nil {
			var ee *exec.ExitError
			if ok := asExitError(err, &ee); ok {
				code = ee.ExitCode()
			} else {
				t.Fatalf("run %v: %v", args, err)
			}
		}
		return string(out), code
	}
}

func asExitError(err error, target **exec.ExitError) bool {
	if ee, ok := err.(*exec.ExitError); ok {
		*target = ee
		return true
	}
	return false
}
