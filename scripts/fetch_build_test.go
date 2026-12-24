package scripts

import (
	"archive/zip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// fetch-build.sh (#3960) downloads the build CI already made instead of making
// it again. These tests run it against a fake gh (fixture JSON through the real
// jq, so the script's filters are tested too) and a fake docker that keeps its
// tags as files.

const fetchHead = "1111111111111111111111111111111111111111"
const fetchOld = "2222222222222222222222222222222222222222"
const fetchMain = "3333333333333333333333333333333333333333"

const fetchFakeGH = `#!/usr/bin/env bash
# gh api <path> [--jq <expr>], answered from fixtures.
[ "$1" = api ] || exit 9
path=$2; shift 2
expr=.
[ "${1:-}" != --jq ] || expr=$2
key=$(printf '%s' "${path#repos/hyperscaleav/omniglass/}" | tr -c 'a-z0-9' '_')
case "$path" in
*/zip) cat "$FAKE/build.zip"; exit 0 ;;
esac
[ -f "$FAKE/$key.json" ] || { echo "fake gh: no fixture $key for $path" >&2; exit 9; }
jq -r "$expr" "$FAKE/$key.json"
`

const fetchFakeDocker = `#!/usr/bin/env bash
# Tags are files in $FAKE/tags holding "<id> <version label>".
echo "$*" >>"$FAKE/docker.log"
t() { printf '%s/tags/%s' "$FAKE" "$(printf '%s' "$1" | tr '/:' '__')"; }
case "$1 $2" in
"image inspect")
  shift 2; fmt=""
  [ "$1" != -f ] || { fmt=$2; shift 2; }
  [ -f "$(t "$1")" ] || exit 1
  read -r id ver <"$(t "$1")"
  case "$fmt" in *Id*) echo "$id" ;; *) echo "$ver" ;; esac ;;
"load "*) echo "new $FAKE_VERSION" >"$(t omniglass:dev)"; echo "new $FAKE_VERSION" >"$(t "omniglass:dev-$FAKE_VERSION")" ;;
"tag "*) cp "$(t "$2")" "$(t "$3")" ;;
"rmi "*|"image rm") rm -- "$(t "${@: -1}")" ;;
"pull "*) echo "main ${FAKE_PULL_LABEL:-latest}" >"$(t "${@: -1}")" ;;
"create "*) echo cid ;;
"cp "*) cp "$FAKE/main-binary" "$3" ;;
"rm "*) ;;
*) echo "fake docker: $*" >&2; exit 9 ;;
esac
`

type fetchEnv struct {
	t              *testing.T
	ws, fake, path string
	version        string
	pullLabel      string // the version label of a pulled image
}

func newFetchEnv(t *testing.T) *fetchEnv {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not installed")
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("CI builds linux/amd64 only, and the script refuses elsewhere")
	}
	root := t.TempDir()
	e := &fetchEnv{t: t, ws: filepath.Join(root, "work"), fake: filepath.Join(root, "fake"), version: "abc1234"}
	b, err := os.ReadFile("fetch-build.sh")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, e.ws, "scripts/fetch-build.sh", string(b))
	bin := filepath.Join(root, "bin")
	for name, body := range map[string]string{"gh": fetchFakeGH, "docker": fetchFakeDocker} {
		writeFile(t, bin, name, body)
		if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.path = bin + string(os.PathListSeparator) + os.Getenv("PATH")
	writeFile(t, e.fake, "tags/.keep", "")
	e.fixture("pulls/7", `{"head":{"sha":"`+fetchHead+`"}}`)
	return e
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9]`)

func (e *fetchEnv) fixture(path, json string) {
	writeFile(e.t, e.fake, nonAlnum.ReplaceAllString(path, "_")+".json", json)
}

func (e *fetchEnv) runs(json string) {
	e.fixture("actions/workflows/test.yml/runs?head_sha="+fetchHead+"&event=pull_request&per_page=50",
		`{"workflow_runs":[`+json+`]}`)
}

func (e *fetchEnv) artifacts(run int, headSHA string) {
	e.fixture("actions/runs/"+strconv.Itoa(run)+"/artifacts",
		`{"artifacts":[{"id":99,"name":"omniglass-build","expired":false,"workflow_run":{"head_sha":"`+headSHA+`"}}]}`)
}

func (e *fetchEnv) zip() {
	e.t.Helper()
	f, err := os.Create(filepath.Join(e.fake, "build.zip"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	for name, body := range map[string]string{
		"image.tar.zst": "image",
		"omniglass":     "#!/bin/sh\necho omniglass version " + e.version + "\n",
	} {
		out, err := w.Create(name)
		if err != nil {
			e.t.Fatal(err)
		}
		if _, err := out.Write([]byte(body)); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		e.t.Fatal(err)
	}
}

func (e *fetchEnv) run(args ...string) (string, int) {
	e.t.Helper()
	cmd := exec.Command("bash", append([]string{"scripts/fetch-build.sh"}, args...)...)
	cmd.Dir = e.ws
	cmd.Env = append(os.Environ(), "PATH="+e.path, "FAKE="+e.fake, "FAKE_VERSION="+e.version, "FAKE_PULL_LABEL="+e.pullLabel)
	out, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); ok {
		return string(out), exit.ExitCode()
	} else if err != nil {
		e.t.Fatal(err)
	}
	return string(out), 0
}

func (e *fetchEnv) tag(name string) string {
	b, err := os.ReadFile(filepath.Join(e.fake, "tags", strings.NewReplacer("/", "_", ":", "_").Replace(name)))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (e *fetchEnv) nothingFetched(out string) {
	e.t.Helper()
	log, _ := os.ReadFile(filepath.Join(e.fake, "docker.log"))
	for _, verb := range []string{"build", "load", "pull"} {
		if strings.Contains("\n"+string(log), "\n"+verb) {
			e.t.Errorf("docker %s ran:\n%s", verb, log)
		}
	}
	if _, err := os.Stat(filepath.Join(e.ws, "bin/omniglass")); err == nil {
		e.t.Errorf("a binary was installed:\n%s", out)
	}
}

func TestFetchBuildLoadsTheHeadsBuildAndKeepsTheSharedTag(t *testing.T) {
	e := newFetchEnv(t)
	e.runs(`{"id":5,"status":"completed","conclusion":"success"}`)
	e.artifacts(5, fetchHead)
	e.zip()
	writeFile(t, e.fake, "tags/omniglass_dev", "mine localbuild\n")
	out, code := e.run("pr", "7")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got := e.tag("omniglass:dev-abc1234"); got != "new abc1234" {
		t.Errorf("the private tag is %q", got)
	}
	if got := e.tag("omniglass:dev"); got != "mine localbuild" {
		t.Errorf("the shared omniglass:dev moved to %q", got)
	}
	if st, err := os.Stat(filepath.Join(e.ws, "bin/omniglass")); err != nil || st.Mode()&0o100 == 0 {
		t.Errorf("bin/omniglass is not an executable: %v", err)
	}
	marker, err := os.ReadFile(filepath.Join(e.ws, "bin/omniglass.fetched"))
	if err != nil || strings.TrimSpace(string(marker)) != "abc1234 "+fetchHead {
		t.Errorf("marker %q, %v", marker, err)
	}
}

func TestFetchBuildLeavesNoSharedTagWhereThereWasNone(t *testing.T) {
	e := newFetchEnv(t)
	e.runs(`{"id":5,"status":"completed","conclusion":"success"}`)
	e.artifacts(5, fetchHead)
	e.zip()
	if out, code := e.run("pr", "7"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got := e.tag("omniglass:dev"); got != "" {
		t.Errorf("the shared omniglass:dev was created: %q", got)
	}
}

func TestFetchBuildRefusesAnOlderHeadsBuild(t *testing.T) {
	e := newFetchEnv(t)
	e.runs(`{"id":5,"status":"completed","conclusion":"success"}`)
	e.artifacts(5, fetchOld)
	e.zip()
	out, code := e.run("pr", "7")
	if code == 0 {
		t.Fatalf("an older head's build was taken:\n%s", out)
	}
	e.nothingFetched(out)
}

func TestFetchBuildSaysWhyThereIsNoBuild(t *testing.T) {
	for name, c := range map[string]struct{ runs, want string }{
		"no run":        {``, "no test run"},
		"still running": {`{"id":5,"status":"in_progress","conclusion":null}`, "still running"},
		"failed":        {`{"id":5,"status":"completed","conclusion":"failure"}`, "did not succeed"},
		"no image":      {`{"id":6,"status":"completed","conclusion":"success"}`, "did not change the app"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newFetchEnv(t)
			e.runs(c.runs)
			e.fixture("actions/runs/6/artifacts", `{"artifacts":[]}`)
			out, code := e.run("pr", "7")
			if code == 0 || !strings.Contains(out, c.want) {
				t.Fatalf("exit %d, want %q in:\n%s", code, c.want, out)
			}
			e.nothingFetched(out)
		})
	}
}

// publishedMain sets up main's last published image with the given version label.
func publishedMain(t *testing.T, label string) *fetchEnv {
	t.Helper()
	e := newFetchEnv(t)
	e.version, e.pullLabel = fetchMain, label
	e.fixture("actions/workflows/image.yml/runs?branch=main&event=push&status=success&per_page=1",
		`{"workflow_runs":[{"head_sha":"`+fetchMain+`"}]}`)
	e.fixture("commits/main", `{"sha":"`+fetchMain+`"}`)
	writeFile(t, e.fake, "main-binary", "#!/bin/sh\necho omniglass version "+fetchMain+"\n")
	return e
}

// An image labelled with its commit is one the lab runs as is (#3970). One
// published before that is labelled "latest", and the lab has to be told to run
// it with --image.
func TestFetchBuildTakesMainsPublishedImage(t *testing.T) {
	for name, c := range map[string]struct {
		label string
		named bool // the lab is told which image to run
	}{
		"labelled with its commit": {fetchMain, false},
		"labelled latest":          {"latest", true},
	} {
		t.Run(name, func(t *testing.T) {
			e := publishedMain(t, c.label)
			out, code := e.run("main")
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if got := e.tag("omniglass:dev-" + fetchMain); got != "main "+c.label {
				t.Errorf("the private tag is %q:\n%s", got, out)
			}
			if got := strings.Contains(out, "--image omniglass:dev-"+fetchMain); got != c.named {
				t.Errorf("says to pass --image: %v, want %v:\n%s", got, c.named, out)
			}
			want := fetchMain + " " + fetchMain
			if c.named {
				want += " omniglass:dev-" + fetchMain
			}
			marker, err := os.ReadFile(filepath.Join(e.ws, "bin/omniglass.fetched"))
			if err != nil || strings.TrimSpace(string(marker)) != want {
				t.Errorf("marker %q, want %q, %v", marker, want, err)
			}
			if _, err := os.Stat(filepath.Join(e.ws, "bin/omniglass")); err != nil {
				t.Error(err)
			}
		})
	}
}

// A next-day check must still find the build (#3960).
func TestSharedBuildIsKeptForDays(t *testing.T) {
	b, err := os.ReadFile("../.github/workflows/test.yml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`name: omniglass-build\n(?:.*\n){1,5}?\s*retention-days: (\d+)`).FindSubmatch(b)
	if m == nil {
		t.Fatal("test.yml uploads no omniglass-build with a retention")
	}
	if days, _ := strconv.Atoi(string(m[1])); days < 5 {
		t.Errorf("omniglass-build is kept %d day(s), want at least 5", days)
	}
}

func TestMakeFetchBuildNeverBuilds(t *testing.T) {
	for _, args := range [][]string{{"fetch-build", "PR=7"}, {"fetch-build", "MAIN=1"}} {
		cmd := exec.Command("make", append([]string{"-n", "-C", ".."}, args...)...)
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "scripts/fetch-build.sh") || strings.Contains(string(out), "docker build") {
			t.Errorf("make %v: %v\n%s", args, err, out)
		}
	}
}
