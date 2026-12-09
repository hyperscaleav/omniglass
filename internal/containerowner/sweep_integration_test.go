package containerowner

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"sync"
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

// ownerThatDies starts a process that stays alive until the returned func
// kills and reaps it, and returns its pid. A container labelled with it has a
// live owner, so no sweep running at the same time (every package that starts
// a container runs one) can take it; once the func has run, the owner is dead
// and the container is an orphan. The test needs that order: it must read the
// orphan's volume before any sweep may remove it.
func ownerThatDies(t *testing.T) (pid int, die func()) {
	t.Helper()
	cmd := exec.Command("sleep", "600")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start owner: %v", err)
	}
	pid = cmd.Process.Pid
	var once sync.Once
	die = func() {
		once.Do(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		})
	}
	t.Cleanup(die)
	return pid, die
}

// eventually polls until ok, up to a minute. A sweep that returns while
// another process's sweep is still removing the same container leaves it
// visible for a moment; the outcome the test holds is that it goes.
func eventually(ok func() bool) bool {
	deadline := time.Now().Add(time.Minute)
	for {
		if ok() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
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

	ownerPID, killOwner := ownerThatDies(t)
	orphan := startLabelled(t, ctx, map[string]string{
		LabelHost: hostKey(), LabelPID: strconv.Itoa(ownerPID),
	})
	live := startLabelled(t, ctx, Labels())
	foreign := startLabelled(t, ctx, map[string]string{
		LabelHost: "some-other-host/0", LabelPID: strconv.Itoa(deadPID(t)),
	})

	vols := volumesOf(t, ctx, cli, orphan.GetContainerID())
	if len(vols) == 0 {
		t.Fatal("orphan has no volume; the test would not prove volume removal")
	}

	killOwner()
	if processAlive(ownerPID) {
		t.Skipf("pid %d was reused before the test could use it", ownerPID)
	}

	// The count is not asserted: any other process starting a container on
	// this host runs the same sweep and may reclaim the orphan first, which is
	// the design working. The outcome below is what must hold.
	if _, err := Sweep(ctx); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if !eventually(func() bool { return !exists(ctx, cli, orphan.GetContainerID()) }) {
		t.Error("orphan of a dead owner survived the sweep")
	}
	for _, v := range vols {
		gone := func() bool {
			_, err := cli.VolumeInspect(ctx, v, client.VolumeInspectOptions{})
			return err != nil
		}
		if !eventually(gone) {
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

// The daemon's error for a container that is not there is what a sweep sees
// when another process's sweep removed the orphan first. It is a real client
// error, which carries no NotFound method, so the test asks the daemon.
func TestIsGoneRecognisesTheDaemonsNoSuchContainer(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cli, err := testcontainers.NewDockerClientWithOpts(ctx)
	if err != nil {
		t.Fatalf("docker client: %v", err)
	}
	defer cli.Close()

	_, err = cli.ContainerRemove(ctx, "omniglass-no-such-container", client.ContainerRemoveOptions{Force: true})
	if err == nil {
		t.Fatal("removing a container that does not exist succeeded")
	}
	if !isGone(err) {
		t.Errorf("isGone(%T %q) = false, want true: the sweep would report a race it expects as a failure", err, err)
	}
	if isGone(errors.New("daemon unreachable")) {
		t.Error("isGone(a plain error) = true, want false")
	}
}
