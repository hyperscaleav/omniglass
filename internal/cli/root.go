// Package cli is the single binary's command surface: the run modes (server,
// migrate) for the walking skeleton. Operator/dev subcommands (thin API
// clients, never direct Postgres) and the outpost run mode arrive in later slices.
package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/hyperscaleav/omniglass/internal/config"
	"github.com/hyperscaleav/omniglass/internal/embeddedpg"
	"github.com/spf13/cobra"
)

func newRoot(version, imageDigest string) *cobra.Command {
	root := &cobra.Command{
		Use:           "omniglass",
		Short:         "Omniglass control plane (walking skeleton)",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	// cobra's Print* default to stderr; route them to stdout so future data
	// commands stay pipeable. Errors continue through Execute -> os.Stderr.
	root.SetOut(os.Stdout)

	// Hand-written commands: the run modes and the trusted bootstrap lane.
	root.AddCommand(
		newServerCmd(version),
		newMigrateCmd(),
		newBootstrapCmd(),
		newTokenCmd(),
		newSetPasswordCmd(),
		newSeedDevCmd(),
		newSimCmd(),
		newLabCmd(version, imageDigest),
		newPlatformCmd(),
		newMCPCmd(version),
		newOmnibotCmd(version),
	)
	// Generated commands: one per API operation, sharing the connection flags.
	// The two sets compose on the same root; regeneration touches only the
	// generated set.
	addClientFlags(root)
	graftGeneratedOnto(root, generatedCommands())

	// The edge run mode hangs off the generated `outpost` group rather than the
	// root, so `outpost run` sits beside `outpost list`. Attached after generation
	// because the group is generated; if the API ever stops exposing outpost
	// routes the mode would vanish silently, which TestOutpostRunIsReachable
	// catches.
	if g, _, err := root.Find([]string{"outpost"}); err == nil && g != root {
		g.AddCommand(newOutpostRunCmd(version))
	}

	rejectUnknownVerbs(root)

	return root
}

// groupAnnotation marks a command that is a pure group (children, no action of
// its own) so the docs generator and the docs-invocation check can still tell it
// from a runnable command after rejectUnknownVerbs gives it a RunE.
const groupAnnotation = "omniglass/group"

// IsGroup reports whether cmd is a pure command group: it only routes to its
// subcommands and takes no arguments of its own.
func IsGroup(cmd *cobra.Command) bool { return cmd.Annotations[groupAnnotation] == "true" }

// rejectUnknownVerbs walks the assembled tree and makes every pure group (children,
// no Run/RunE) reject an unrecognised positional. Cobra's own legacyArgs check
// applies only to the root, and it validates Args only on a runnable command, so
// a bare `Args: cobra.NoArgs` on a group is ignored and `component alarm raise x`
// would print help and exit 0. The group therefore gets a RunE that prints help
// when invoked bare and otherwise fails through cobra.NoArgs, whose message is
// `unknown command "raise" for "omniglass component alarm"`.
func rejectUnknownVerbs(parent *cobra.Command) {
	for _, c := range parent.Commands() {
		if c.HasSubCommands() && c.Run == nil && c.RunE == nil {
			c.Args = cobra.NoArgs
			c.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
			if c.Annotations == nil {
				c.Annotations = map[string]string{}
			}
			c.Annotations[groupAnnotation] = "true"
		}
		rejectUnknownVerbs(c)
	}
}

// Root returns the fully assembled command tree without executing it. It is the
// seam the docs generator (cmd/docsgen) walks to render the CLI reference, so the
// reference is always the real command surface, never a hand-maintained copy.
func Root(version string) *cobra.Command { return newRoot(version, "") }

// reportError writes the one-line summary every failed command ends on, after
// any body it already printed to stderr. The line starts with the literal
// `error:`: the demo tapes cut stderr there with `sed '/^error:/,$d'` to leave
// only the server's problem body for jq (#3026).
func reportError(w io.Writer, err error) {
	fmt.Fprintln(w, "error:", err)
}

// Execute runs the root command. version is the build-time-injected release
// tag (or "dev" for local builds), surfaced via `omniglass --version`;
// imageDigest is the release image's digest, injected beside it (empty for
// any other build), which `lab run` pulls by.
func Execute(version, imageDigest string) {
	// The embedded Postgres's helper is this same program, started with an
	// argument of its own. It never returns from here.
	embeddedpg.RunHelper()
	// .env, then .env.local, from the working directory (#2223), under what
	// the shell already set: a lab's Bedrock five live in .env.local and
	// reach the server with nothing exported.
	if _, err := config.LoadDotEnvFromWorkingDir(); err != nil {
		reportError(os.Stderr, err)
		os.Exit(1)
	}
	if err := newRoot(version, imageDigest).Execute(); err != nil {
		reportError(os.Stderr, err)
		os.Exit(1)
	}
}

// cfg resolves runtime configuration from the environment. Centralized here so
// every run mode reads the same resolved Config.
func cfg() config.Config { return config.Load() }

// graftGeneratedOnto adds the generated commands to root. A generated group
// that shares its name with a hand-written one (`lab`, whose calendar is an API
// route beside the hand-written run modes) hands its children to the
// hand-written group instead of shadowing it, so `omniglass lab calendar list`
// sits beside `omniglass lab run`.
func graftGeneratedOnto(root *cobra.Command, generated []*cobra.Command) {
	for _, g := range generated {
		if existing, _, err := root.Find([]string{g.Name()}); err == nil && existing != root && existing.Name() == g.Name() {
			for _, child := range g.Commands() {
				existing.AddCommand(child)
			}
			continue
		}
		root.AddCommand(g)
	}
}
