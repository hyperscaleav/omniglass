package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/cli"
	"github.com/hyperscaleav/omniglass/internal/config"
	"github.com/spf13/cobra"
)

// The CLI reference renders every flag's default, so a default read from the
// environment put whatever the person running `make gen` had exported into a
// committed, published page: their bearer token among it (#979). The page is
// a function of the code alone.

// TestTheReferenceIgnoresTheCallersEnvironment renders the reference with
// every variable the binary reads unset, then again with each set to a value
// only the environment could supply, and requires the two to be identical.
func TestTheReferenceIgnoresTheCallersEnvironment(t *testing.T) {
	for _, v := range config.Registry {
		t.Setenv(v.Key, "")
	}
	clean := joined(reference(cli.Root("(version)")))

	sentinels := map[string]string{}
	for _, v := range config.Registry {
		val := "sentinel-" + strings.ToLower(v.Key) + "-q7x"
		sentinels[v.Key] = val
		t.Setenv(v.Key, val)
	}
	dirty := joined(reference(cli.Root("(version)")))

	for k, v := range sentinels {
		if bytes.Contains(dirty, []byte(v)) {
			t.Errorf("the reference prints the value of $%s", k)
		}
	}
	if !bytes.Equal(clean, dirty) {
		cl, dl := strings.Split(string(clean), "\n"), strings.Split(string(dirty), "\n")
		for i := 0; i < len(cl) && i < len(dl); i++ {
			if cl[i] != dl[i] {
				t.Fatalf("the reference changes with the environment, first at line %d:\n  unset: %s\n  set:   %s", i+1, cl[i], dl[i])
			}
		}
		t.Fatalf("the reference changes with the environment (%d vs %d lines)", len(cl), len(dl))
	}
}

// bearerShape is the shape auth.NewBearerToken mints: the scheme, an 8-hex
// locator, and 24 random bytes in unpadded base64url.
var bearerShape = regexp.MustCompile(`ogp_[0-9a-f]{8}_[A-Za-z0-9_-]{32}`)

// TestTheCommittedReferenceCarriesNoToken checks the page as committed, the
// one the docs site publishes, for anything shaped like a bearer token.
func TestTheCommittedReferenceCarriesNoToken(t *testing.T) {
	files, err := filepath.Glob("../../" + dir + "/*.md")
	if err != nil || len(files) == 0 {
		t.Fatalf("no committed reference pages under %s: %v", dir, err)
	}
	for _, f := range files {
		page, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read the committed reference: %v", err)
		}
		if m := bearerShape.Find(page); m != nil {
			t.Errorf("%s carries a bearer token (%s...); regenerate it with no token exported", f, m[:12])
		}
	}
}

// TestARunnableGroupKeepsItsArguments renders a command that runs on its own
// argument and also has subcommands (`omniglass outpost simulation <name>` beside
// `outpost simulation observation`), and requires the usage line to keep the
// argument: the reference had printed such a group as taking flags only.
func TestARunnableGroupKeepsItsArguments(t *testing.T) {
	root := &cobra.Command{Use: "omniglass"}
	get := &cobra.Command{Use: "simulation <name>", Args: cobra.ExactArgs(1), RunE: func(*cobra.Command, []string) error { return nil }}
	get.AddCommand(&cobra.Command{Use: "observation", RunE: func(*cobra.Command, []string) error { return nil }})
	root.AddCommand(get)

	page := string(joined(reference(root)))
	if !strings.Contains(page, "```\nomniglass simulation <name>") {
		t.Errorf("the runnable group's usage line lost its argument:\n%s", page)
	}
	if strings.Contains(page, "[command]") {
		t.Errorf("a usage line names [command]:\n%s", page)
	}
}

// joined is every page in name order, for assertions that do not care which
// page a fact lands on.
func joined(pages map[string][]byte) []byte {
	var names []string
	for n := range pages {
		names = append(names, n)
	}
	sort.Strings(names)
	var b bytes.Buffer
	for _, n := range names {
		b.Write(pages[n])
	}
	return b.Bytes()
}

// Every top-level command gets its own page, the index lists them, and the
// old-anchor script knows each group.
func TestEachTopLevelCommandHasAPage(t *testing.T) {
	root := &cobra.Command{Use: "omniglass"}
	for _, n := range []string{"alpha", "beta-gamma"} {
		g := &cobra.Command{Use: n, Short: "the " + n + " group"}
		g.AddCommand(&cobra.Command{Use: "list", Short: "List it", RunE: func(*cobra.Command, []string) error { return nil }})
		root.AddCommand(g)
	}
	pages := reference(root)
	for _, n := range []string{"alpha", "beta-gamma"} {
		p := string(pages[n+".md"])
		if !strings.Contains(p, "## `omniglass "+n+"`") || !strings.Contains(p, "### `omniglass "+n+" list`") {
			t.Errorf("%s page lacks its command tree:\n%s", n, p)
		}
		if !strings.Contains(string(pages["index.md"]), "(/reference/cli/"+n+"/)") || !strings.Contains(string(pages["index.md"]), `"`+n+`"`) {
			t.Errorf("the index does not list or redirect %s", n)
		}
	}
	if strings.Contains(string(pages["alpha.md"]), "beta-gamma") {
		t.Error("a page carries another group's commands")
	}
}
