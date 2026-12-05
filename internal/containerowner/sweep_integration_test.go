package containerowner

import (
	"context"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
)

// deadPID returns the pid of a process that has already exited and been
// reaped, the state a SIGKILLed test binary leaves behind.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("run true: %v", err)
	}
	pid := cmd.Process.Pid
	if processAlive(pid) {
		t.Skipf("pid %d was reused before the test could use it", pid)
	}
	return pid
}

// startLabelled starts a postgres:18 container (the image every harness uses,
// so it is already pulled, and it declares a data VOLUME, which is the part a
// careless removal leaks) that idles under the given owner labels.
func startLabelled(t *testing.T, ctx context.Context, labels map[string]string) testcontainers.Container {
	t.Helper()
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:      "postgres:18",
			Entrypoint: []string{"sleep"},
			Cmd:        []string{"300"},
			Labels:     labels,
		},
		Started: true,
	})
	if err != nil {
		_ = testcontainers.TerminateContainer(c)
		t.Fatalf("start container: %v", err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(c) })
	return c
}

func volumesOf(t *testing.T, ctx context.Context, cli *testcontainers.DockerClient, id string) []string {
	t.Helper()
	res, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect %s: %v", id, err)
	}
	var names []string
	for _, m := range res.Container.Mounts {
		if m.Type == "volume" {
			names = append(names, m.Name)
		}
	}
	return names
}

func exists(ctx context.Context, cli *testcontainers.DockerClient, id string) bool {
	_, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	return err == nil
}

func TestSweepRemovesDeadOwnersContainerAndVolumeAndSparesLiveOwner(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	t.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	cli, err := testcontainers.NewDockerClientWithOpts(ctx)
	if err != nil {
		t.Fatalf("docker client: %v", err)
	}
	defer cli.Close()

	orphan := startLabelled(t, ctx, map[string]string{
		LabelHost: hostKey(), LabelPID: strconv.Itoa(deadPID(t)),
	})
	live := startLabelled(t, ctx, Labels())
	foreign := startLabelled(t, ctx, map[string]string{
		LabelHost: "some-other-host/0", LabelPID: strconv.Itoa(deadPID(t)),
	})

	vols := volumesOf(t, ctx, cli, orphan.GetContainerID())
	if len(vols) == 0 {
		t.Fatal("orphan has no volume; the test would not prove volume removal")
	}

	// The count is not asserted: any other process starting a container on
	// this host runs the same sweep and may reclaim the orphan first, which is
	// the design working. The outcome below is what must hold.
	if _, err := Sweep(ctx); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if exists(ctx, cli, orphan.GetContainerID()) {
		t.Error("orphan of a dead owner survived the sweep")
	}
	for _, v := range vols {
		if _, err := cli.VolumeInspect(ctx, v, client.VolumeInspectOptions{}); err == nil {
			t.Errorf("orphan's volume %s survived the sweep", v)
		}
	}
	if !exists(ctx, cli, live.GetContainerID()) {
		t.Error("a live owner's container was swept")
	}
	if !exists(ctx, cli, foreign.GetContainerID()) {
		t.Error("another host's container was swept")
	}
}
