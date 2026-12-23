package scripts

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// EXTRA_CA_CERT (#3962) names one more certificate the image build trusts, for a
// machine behind a proxy that checks secure connections. It reaches the build as
// a BuildKit secret, so it is never part of a layer.

const extraCASecret = "--secret id=extra_ca,src="

// imageBuildLines are the docker build lines of a make dry run.
func imageBuildLines(t *testing.T, env []string, args ...string) []string {
	t.Helper()
	cmd := exec.Command("make", append([]string{"-n", "-C", ".."}, args...)...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make %v: %v\n%s", args, err, out)
	}
	joined := strings.ReplaceAll(string(out), "\\\n", " ")
	var lines []string
	for _, line := range strings.Split(joined, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "docker build ") {
			lines = append(lines, line)
		}
	}
	return lines
}

func envWithoutExtraCA() []string {
	var env []string
	for _, kv := range cleanMakeEnv() {
		if !strings.HasPrefix(kv, "EXTRA_CA_CERT=") {
			env = append(env, kv)
		}
	}
	return env
}

func TestMakeImageBuildsTakeTheExtraCA(t *testing.T) {
	without := envWithoutExtraCA()
	with := append(envWithoutExtraCA(), "EXTRA_CA_CERT=/tmp/extra.pem")
	for _, target := range append([]string{"all", "image"}, privateTargets...) {
		lines := imageBuildLines(t, with, target, "ID=x")
		if len(lines) == 0 {
			t.Errorf("make %s builds no image", target)
		}
		for _, line := range lines {
			if !strings.Contains(line, extraCASecret+`"/tmp/extra.pem"`) {
				t.Errorf("make %s: build does not take EXTRA_CA_CERT: %s", target, line)
			}
		}
		for _, line := range imageBuildLines(t, without, target, "ID=x") {
			if strings.Contains(line, "--secret") {
				t.Errorf("make %s without EXTRA_CA_CERT must pass no secret: %s", target, line)
			}
		}
	}
}

// Every Dockerfile step that can download mounts the secret, and nothing else
// touches it: a COPY, ADD, ARG or ENV would leave it in a layer or the config.
func TestDockerfileDownloadStepsTrustTheExtraCA(t *testing.T) {
	b, err := os.ReadFile("../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	var code []string
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			code = append(code, line)
		}
	}
	joined := strings.ReplaceAll(strings.Join(code, "\n"), "\\\n", " ")
	downloads := regexp.MustCompile(`\b(npm install|pnpm install|go mod download|go build)\b`)
	found := 0
	for _, line := range strings.Split(joined, "\n") {
		if strings.HasPrefix(line, "RUN ") && downloads.MatchString(line) {
			found++
			trust := "SSL_CERT_FILE=/run/secrets/extra_ca"
			if strings.Contains(line, "npm install") {
				trust = "NODE_EXTRA_CA_CERTS=/run/secrets/extra_ca"
			}
			rest := line
			for _, want := range []string{"--mount=type=secret,id=extra_ca ", "[ ! -f /run/secrets/extra_ca ] || export " + trust + ";"} {
				if !strings.Contains(rest, want) {
					t.Errorf("step lacks %q: %s", want, line)
				}
				rest = strings.Replace(rest, want, "", 1)
			}
			if strings.Contains(rest, "extra_ca") {
				t.Errorf("a download step may only mount and trust the extra certificate: %s", line)
			}
			continue
		}
		if strings.Contains(line, "extra_ca") {
			t.Errorf("only a download step may name the extra certificate: %s", line)
		}
	}
	if found != 5 {
		t.Errorf("found %d download steps, want 5", found)
	}
}
