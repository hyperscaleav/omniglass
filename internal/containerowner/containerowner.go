// Package containerowner reclaims Docker containers whose starting process
// was killed before it could remove them.
//
// The testcontainers reaper (ryuk) is disabled in this repo (see
// internal/storage/storagetest), so a process that starts a Postgres container
// is the only thing that removes it. A SIGKILL (a test timeout, an interrupted
// make, an agent session torn down) skips that cleanup, and the container,
// with its data volume, then lives until someone removes it by hand (#3232).
//
// The fix is two halves of one contract. Every container a process starts
// carries [Labels]: the owner's host key and pid. Before starting one, the
// process calls [Sweep], which removes every container labelled with this
// host key whose owner pid is no longer running, volumes included. A leak
// therefore lasts at most until the next start on the same host.
//
// Sweep is conservative by construction: a container it cannot attribute (no
// labels, another host, an unreadable pid) is never touched, and a live pid,
// even one the kernel reused after the owner died, spares its container. The
// failure mode is a leak that survives one more sweep, never a live run's
// database removed from under it.
package containerowner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
)

const (
	// LabelHost is the owner's host key: the hostname (for a reader), the
	// kernel's boot id and the pid namespace. A pid means the same process
	// only within one pid namespace of one running kernel, and the daemon may
	// be shared by many machines (DOCKER_HOST) whose hostnames collide, so
	// the boot id and namespace, not the hostname, are what make the key
	// exact. Where either cannot be read the key is empty and nothing is
	// ever swept.
	LabelHost = "org.omniglass.owner.host"
	// LabelPID is the owner process's pid in that namespace.
	LabelPID = "org.omniglass.owner.pid"
)

// Labels returns the owner labels for this process.
func Labels() map[string]string {
	return map[string]string{
		LabelHost: hostKey(),
		LabelPID:  strconv.Itoa(os.Getpid()),
	}
}

// WithOwner is the testcontainers request option that applies [Labels].
func WithOwner() testcontainers.CustomizeRequestOption {
	return testcontainers.WithLabels(Labels())
}

// Container is the part of a listed container [Orphans] reads.
type Container struct {
	ID     string
	Labels map[string]string
}

// Orphans returns the IDs of the containers labelled with host whose owner
// pid is not alive. Pure: the docker listing and the liveness probe are
// inputs, so the decision is unit-testable without either.
func Orphans(cs []Container, host string, alive func(pid int) bool) []string {
	if host == "" {
		return nil
	}
	var ids []string
	for _, c := range cs {
		if c.Labels[LabelHost] != host {
			continue
		}
		pid, err := strconv.Atoi(c.Labels[LabelPID])
		if err != nil || pid <= 0 {
			continue
		}
		if !alive(pid) {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

// Sweep removes this host's containers whose owner has died, with their
// volumes, and reports how many it removed. Errors are returned for logging;
// a caller should not fail its own start on them, since a sweep that cannot
// run leaves things no worse than before it existed.
func Sweep(ctx context.Context) (int, error) {
	host := hostKey()
	cli, err := testcontainers.NewDockerClientWithOpts(ctx)
	if err != nil {
		return 0, fmt.Errorf("containerowner: docker client: %w", err)
	}
	defer cli.Close()

	res, err := cli.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: make(client.Filters).Add("label", LabelHost+"="+host),
	})
	if err != nil {
		return 0, fmt.Errorf("containerowner: list containers: %w", err)
	}
	cs := make([]Container, 0, len(res.Items))
	for _, s := range res.Items {
		cs = append(cs, Container{ID: s.ID, Labels: s.Labels})
	}

	var errs []error
	n := 0
	for _, id := range Orphans(cs, host, processAlive) {
		_, err := cli.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		switch {
		case err == nil:
			n++
		case isGone(err):
			// Another process's sweep got there first.
		default:
			errs = append(errs, fmt.Errorf("containerowner: remove %s: %w", id, err))
		}
	}
	return n, errors.Join(errs...)
}

// isGone reports whether a remove failed only because the container is
// already gone or already being removed: the race two concurrent sweeps run.
// The daemon's errors carry no NotFound or Conflict method, so they are read
// through containerd's errdefs, which maps the HTTP status.
func isGone(err error) bool {
	return cerrdefs.IsNotFound(err) || cerrdefs.IsConflict(err)
}

// hostKey identifies this process's pid namespace on this running kernel
// (see LabelHost), or is empty when that cannot be established.
func hostKey() string {
	ns := pidNamespace()
	if ns == "" {
		return ""
	}
	h, _ := os.Hostname()
	return h + "/" + ns
}

// SweepLogged runs [Sweep] and reports what it did on stderr, never failing:
// the form every container start calls, right before it starts its own.
func SweepLogged(ctx context.Context) {
	n, err := Sweep(ctx)
	if n > 0 {
		fmt.Fprintf(os.Stderr, "containerowner: removed %d container(s) left by killed processes\n", n)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "containerowner: sweep: %v\n", err)
	}
}
