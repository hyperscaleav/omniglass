package cli

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hyperscaleav/omniglass/internal/lab"
	labscenario "github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// newLabSandboxCmd is `omniglass lab sandbox` (#3945, ADR-3945): the lab, sealed
// in one container and thrown away after, for trying a build nobody has
// approved. It is lab run's plan under the same flags where it takes them, so
// it takes none that would keep data, open the console to a network, or hand
// the build something of this shell's.
func newLabSandboxCmd(version, imageDigest string) *cobra.Command {
	f := labFlags{imageDigest: imageDigest, listen: lab.DefaultListen, sandbox: true}
	f.script.ephemeral = true
	cmd := &cobra.Command{
		Use:   "sandbox",
		Short: "Try a build you do not trust yet: the lab sealed in one throwaway container",
		Long: "Runs the omniglass in an image, its database and its simulated fleet in one container that cannot reach " +
			"the internet or this machine, holds none of your keys, and leaves nothing behind. Use it to try a pull " +
			"request before you approve it. Use `omniglass lab run` to learn, to keep data, or for a large fleet.\n\n" +
			"The world is the one `lab run` seeds from the same --scenario, --systems and --scene, served by one outpost. " +
			"Only the image's omniglass binary is used. The console is published on 127.0.0.1 alone.\n\n" +
			"The container shares this machine's kernel, so it is not proof against an attack on the kernel. Building an " +
			"image runs its code outside the sandbox, and so does opening its console in your browser. It needs Docker 28 or newer.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if f.project == "" {
				id := make([]byte, 4)
				if _, err := rand.Read(id); err != nil {
					return err
				}
				f.project = "omniglass-sandbox-" + hex.EncodeToString(id)
			}
			if _, err := labscenario.Shipped(f.scenario); err != nil {
				return fmt.Errorf("a sandbox runs a simulated world: --scenario is one of %s, not %q", strings.Join(labscenario.Names(), ", "), f.scenario)
			}
			ctx, stop := labSignals(cmd.Context(), f.script.whilePID, true)
			defer stop()
			return runLab(ctx, cmd.OutOrStdout(), version, f)
		},
	}
	cmd.Flags().StringVar(&f.image, "image", "", "the omniglass image to try (env OMNIGLASS_LAB_IMAGE); default: the one this binary was built with")
	cmd.Flags().StringVar(&f.scenario, "scenario", lab.DefaultScenario, "the world to seed: "+strings.Join(labscenario.Names(), ", "))
	cmd.Flags().IntVar(&f.systems, "systems", 0, fmt.Sprintf("how many systems the world resolves to; with none, %d with the scenario's own scene (%s), as lab run", lab.DefaultSystems, lab.SceneDefaults()))
	cmd.Flags().StringVar(&f.scene, "scene", "", "layer this scene onto the world ("+strings.Join(labscenario.SceneNames(), ", ")+")")
	cmd.Flags().IntVar(&f.port, "port", 0, "the console's port on 127.0.0.1; 0 lets Docker pick a free one, printed when the sandbox is ready")
	cmd.Flags().StringVar(&f.script.readyFile, "ready-file", "", "once ready, write how to reach the sandbox here, as shell assignments")
	cmd.Flags().IntVar(&f.script.whilePID, "while-pid", 0, "stop the sandbox once this process is gone")
	cmd.Flags().DurationVar(&f.scale.timeout, "ready-timeout", defaultSandboxTimeout, "how long the start may take before the sandbox is removed")
	cmd.Flags().StringVar(&f.project, "project", "", "the Docker compose project name; default: a random one of its own")
	_ = cmd.Flags().MarkHidden("project")
	return cmd
}

// onOneOutpost is the lab's outposts as one that serves every site, the first
// site's, sized for every component, and the pushers as its own.
func onOneOutpost(outposts []lab.SiteOutpost, pushers []lab.Pusher) ([]lab.SiteOutpost, []lab.Pusher) {
	if len(outposts) == 0 {
		return outposts, pushers
	}
	one := outposts[0]
	for _, o := range outposts[1:] {
		one.Components += o.Components
	}
	moved := make([]lab.Pusher, len(pushers))
	for i, p := range pushers {
		p.Outpost = one.Name
		moved[i] = p
	}
	return []lab.SiteOutpost{one}, moved
}
