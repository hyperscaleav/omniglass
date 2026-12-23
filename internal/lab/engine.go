package lab

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strconv"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

// Engine is the slice of the Docker Engine API the lab uses. The runner
// drives this, never the client directly, so its bring-up, teardown and reap
// logic is testable against a fake; the real Engine is the moby client
// (NewDockerEngine), proven against a real daemon by the integration test.
type Engine interface {
	Ping(ctx context.Context) (EngineInfo, error)
	// Resources is the memory and CPUs the daemon's host has, for the
	// scale lab's capacity check.
	Resources(ctx context.Context) (HostResources, error)
	// InspectImage resolves an image reference to the image it names right
	// now: its ID and labels together, so what the build-id check read is
	// the image a container is created from by that ID (#1422).
	InspectImage(ctx context.Context, ref string) (info ImageInfo, found bool, err error)
	PullImage(ctx context.Context, ref string) error
	// CreateNetwork creates a bridge network and returns its ID.
	CreateNetwork(ctx context.Context, n Network) (id string, err error)
	RemoveNetwork(ctx context.Context, name string) error
	Networks(ctx context.Context, labels map[string]string) ([]Resource, error)
	CreateVolume(ctx context.Context, name string, labels map[string]string) error
	RemoveVolume(ctx context.Context, name string) error
	Volumes(ctx context.Context, labels map[string]string) ([]Resource, error)
	// CreateContainer creates and starts a service's container on the
	// network, reachable there by its service name.
	RunContainer(ctx context.Context, svc Service, network string) (id string, err error)
	// RunAttached is RunContainer with the container's stdin attached: the
	// container reads what is written, and sees the end of it when the writer
	// closes or this process dies.
	RunAttached(ctx context.Context, svc Service, network string) (id string, stdin io.WriteCloser, err error)
	// ImageFile reads one regular file out of an image without running anything
	// in it. The container it is read through is never started, carries labels
	// and is gone once the reader is closed.
	ImageFile(ctx context.Context, image, path string, labels map[string]string) (size int64, r io.ReadCloser, err error)
	Inspect(ctx context.Context, id string) (ContainerState, error)
	Wait(ctx context.Context, id string) (exitCode int, err error)
	Logs(ctx context.Context, id string, tail int) (string, error)
	StopAndRemove(ctx context.Context, id string) error
	Containers(ctx context.Context, labels map[string]string) ([]Resource, error)
}

// ImageInfo is one image as the engine resolved a reference to it.
type ImageInfo struct {
	// ID is the content-addressed image ID, which no re-tagging moves.
	ID     string
	Labels map[string]string
}

// EngineInfo is what a ping reports.
type EngineInfo struct {
	APIVersion string
	OSType     string
}

// Network is a bridge network to create. The zero options are a plain bridge.
type Network struct {
	Name   string
	Labels map[string]string
	// Internal gives it no route out.
	Internal bool
	// IPv6 turns IPv6 on for it, off by the daemon's own default otherwise.
	IPv6 bool
	// Options are the bridge driver's.
	Options map[string]string
}

// Resource is a container, network or volume the lab found by its labels.
type Resource struct {
	ID     string
	Name   string
	Labels map[string]string
}

// ContainerState is the part of an inspect the lab reads.
type ContainerState struct {
	Running    bool
	Restarting bool
	Status     string
	ExitCode   int
	// Health is the healthcheck's status, empty without one.
	Health string
	// Published maps a container port to the host address it is bound on.
	Published map[int]string
	// CapAdd and User are what the container runs with, for the
	// integration test's privilege check.
	CapAdd []string
	User   string
}

// dockerEngine is the Engine over the moby client.
type dockerEngine struct {
	c *client.Client
}

// NewDockerEngine connects to the daemon at host, negotiating the API
// version.
func NewDockerEngine(host string) (Engine, error) {
	c, err := client.New(client.WithHost(host))
	if err != nil {
		return nil, err
	}
	return &dockerEngine{c: c}, nil
}

func filters(labels map[string]string) client.Filters {
	f := client.Filters{}
	for _, k := range SortedKeys(labels) {
		f.Add("label", k+"="+labels[k])
	}
	return f
}

func (d *dockerEngine) Ping(ctx context.Context) (EngineInfo, error) {
	r, err := d.c.Ping(ctx, client.PingOptions{NegotiateAPIVersion: true})
	if err != nil {
		return EngineInfo{}, err
	}
	return EngineInfo{APIVersion: r.APIVersion, OSType: r.OSType}, nil
}

func (d *dockerEngine) Resources(ctx context.Context) (HostResources, error) {
	r, err := d.c.Info(ctx, client.InfoOptions{})
	if err != nil {
		return HostResources{}, err
	}
	return HostResources{MemBytes: r.Info.MemTotal, CPUs: r.Info.NCPU}, nil
}

func (d *dockerEngine) InspectImage(ctx context.Context, ref string) (ImageInfo, bool, error) {
	r, err := d.c.ImageInspect(ctx, ref)
	if cerrdefs.IsNotFound(err) {
		return ImageInfo{}, false, nil
	}
	if err != nil {
		return ImageInfo{}, false, err
	}
	if r.Config == nil {
		return ImageInfo{ID: r.ID, Labels: map[string]string{}}, true, nil
	}
	return ImageInfo{ID: r.ID, Labels: r.Config.Labels}, true, nil
}

func (d *dockerEngine) PullImage(ctx context.Context, ref string) error {
	r, err := d.c.ImagePull(ctx, ref, client.ImagePullOptions{})
	if err != nil {
		return err
	}
	defer r.Close()
	return r.Wait(ctx)
}

func (d *dockerEngine) CreateNetwork(ctx context.Context, n Network) (string, error) {
	opts := client.NetworkCreateOptions{Driver: "bridge", Labels: n.Labels, Internal: n.Internal, Options: n.Options}
	if n.IPv6 {
		on := true
		opts.EnableIPv6 = &on
	}
	r, err := d.c.NetworkCreate(ctx, n.Name, opts)
	return r.ID, err
}

func (d *dockerEngine) RemoveNetwork(ctx context.Context, name string) error {
	_, err := d.c.NetworkRemove(ctx, name, client.NetworkRemoveOptions{})
	if cerrdefs.IsNotFound(err) {
		return nil
	}
	return err
}

func (d *dockerEngine) Networks(ctx context.Context, labels map[string]string) ([]Resource, error) {
	r, err := d.c.NetworkList(ctx, client.NetworkListOptions{Filters: filters(labels)})
	if err != nil {
		return nil, err
	}
	var out []Resource
	for _, n := range r.Items {
		out = append(out, Resource{ID: n.ID, Name: n.Name, Labels: n.Labels})
	}
	return out, nil
}

func (d *dockerEngine) CreateVolume(ctx context.Context, name string, labels map[string]string) error {
	_, err := d.c.VolumeCreate(ctx, client.VolumeCreateOptions{Name: name, Labels: labels})
	return err
}

func (d *dockerEngine) RemoveVolume(ctx context.Context, name string) error {
	_, err := d.c.VolumeRemove(ctx, name, client.VolumeRemoveOptions{})
	if cerrdefs.IsNotFound(err) {
		return nil
	}
	return err
}

func (d *dockerEngine) Volumes(ctx context.Context, labels map[string]string) ([]Resource, error) {
	r, err := d.c.VolumeList(ctx, client.VolumeListOptions{Filters: filters(labels)})
	if err != nil {
		return nil, err
	}
	var out []Resource
	for _, v := range r.Items {
		out = append(out, Resource{ID: v.Name, Name: v.Name, Labels: v.Labels})
	}
	return out, nil
}

func (d *dockerEngine) RunContainer(ctx context.Context, svc Service, net string) (string, error) {
	opts, err := createOptions(svc, net)
	if err != nil {
		return "", err
	}
	created, err := d.c.ContainerCreate(ctx, opts)
	if err != nil {
		return "", err
	}
	if _, err := d.c.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return created.ID, err
	}
	return created.ID, nil
}

func (d *dockerEngine) RunAttached(ctx context.Context, svc Service, net string) (string, io.WriteCloser, error) {
	opts, err := createOptions(svc, net)
	if err != nil {
		return "", nil, err
	}
	opts.Config.AttachStdin, opts.Config.OpenStdin, opts.Config.StdinOnce = true, true, true
	created, err := d.c.ContainerCreate(ctx, opts)
	if err != nil {
		return "", nil, err
	}
	// Attached before the start, so nothing written is lost.
	at, err := d.c.ContainerAttach(ctx, created.ID, client.ContainerAttachOptions{Stream: true, Stdin: true})
	if err != nil {
		return created.ID, nil, err
	}
	if _, err := d.c.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		at.Close()
		return created.ID, nil, err
	}
	return created.ID, at.Conn, nil
}

func (d *dockerEngine) ImageFile(ctx context.Context, image, path string, labels map[string]string) (int64, io.ReadCloser, error) {
	created, err := d.c.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:     &container.Config{Image: image, Labels: labels, Entrypoint: []string{"/never-started"}},
		HostConfig: &container.HostConfig{NetworkMode: "none"},
	})
	if err != nil {
		return 0, nil, err
	}
	// Even when ctx has ended, and never for longer than a stuck Docker is worth.
	remove := func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		return d.remove(ctx, created.ID)
	}
	copied, err := d.c.CopyFromContainer(ctx, created.ID, client.CopyFromContainerOptions{SourcePath: path})
	if err != nil {
		return 0, nil, errors.Join(fmt.Errorf("read %s from the image: %w", path, err), remove())
	}
	size, r, err := regularFile(copied.Content)
	if err != nil {
		return 0, nil, errors.Join(fmt.Errorf("read %s from the image: %w", path, err), copied.Content.Close(), remove())
	}
	return size, &closeFunc{Reader: r, close: func() error { return errors.Join(copied.Content.Close(), remove()) }}, nil
}

// closeFunc is a reader whose Close runs close.
type closeFunc struct {
	io.Reader
	close func() error
}

func (c *closeFunc) Close() error { return c.close() }

// regularFile is the one file of an archive Docker made of a path in an image:
// a link or a folder there is refused, never followed.
func regularFile(archive io.Reader) (int64, io.Reader, error) {
	tr := tar.NewReader(archive)
	h, err := tr.Next()
	if err != nil {
		return 0, nil, err
	}
	if h.Typeflag != tar.TypeReg || h.Size == 0 {
		return 0, nil, errors.New("it is not a regular file with something in it")
	}
	return h.Size, io.LimitReader(tr, h.Size), nil
}

// createOptions is the container a service runs as: on the lab network
// under its service name, or in the network namespace of the container its
// NetworkOf names, which gives it no network, alias or published port of its
// own.
func createOptions(svc Service, net string) (client.ContainerCreateOptions, error) {
	cfg := &container.Config{
		Image:      svc.Image,
		Entrypoint: svc.Entrypoint,
		Cmd:        svc.Cmd,
		Env:        svc.Env,
		User:       svc.User,
		Labels:     svc.Labels,
	}
	if len(svc.Health) > 0 {
		cfg.Healthcheck = &container.HealthConfig{
			Test: svc.Health, Interval: time.Second, Timeout: 3 * time.Second, Retries: 60,
			StartInterval: 500 * time.Millisecond,
		}
	}
	host := &container.HostConfig{
		CapAdd:    svc.CapAdd,
		Sysctls:   svc.Sysctls,
		Resources: resources(svc),
	}
	if svc.Restart != "" {
		host.RestartPolicy = container.RestartPolicy{Name: container.RestartPolicyMode(svc.Restart)}
	}
	for _, m := range svc.Mounts {
		host.Mounts = append(host.Mounts, mount.Mount{Type: mount.TypeVolume, Source: m.Volume, Target: m.Target, ReadOnly: m.ReadOnly})
	}
	if p := svc.Publish; p != nil {
		port, err := network.ParsePort(strconv.Itoa(p.ContainerPort) + "/tcp")
		if err != nil {
			return client.ContainerCreateOptions{}, err
		}
		ip, err := netip.ParseAddr(p.HostIP)
		if err != nil {
			return client.ContainerCreateOptions{}, err
		}
		hostPort := ""
		if p.HostPort != 0 {
			hostPort = strconv.Itoa(p.HostPort)
		}
		cfg.ExposedPorts = network.PortSet{port: struct{}{}}
		host.PortBindings = network.PortMap{port: {{HostIP: ip, HostPort: hostPort}}}
	}
	if c := svc.Confine; c != nil {
		c.apply(host)
	}
	opts := client.ContainerCreateOptions{Config: cfg, HostConfig: host, Name: svc.Container}
	if svc.NetworkOf != "" {
		if svc.Publish != nil {
			return client.ContainerCreateOptions{}, fmt.Errorf("%s shares the network of %s, so it cannot publish a port", svc.Name, svc.NetworkOf)
		}
		host.NetworkMode = container.NetworkMode("container:" + svc.NetworkOf)
		return opts, nil
	}
	opts.NetworkingConfig = &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{
		net: {Aliases: append([]string{svc.Name}, svc.Aliases...)},
	}}
	for _, also := range svc.AlsoOn {
		opts.NetworkingConfig.EndpointsConfig[also] = &network.EndpointSettings{}
	}
	return opts, nil
}

func (d *dockerEngine) Inspect(ctx context.Context, id string) (ContainerState, error) {
	r, err := d.c.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return ContainerState{}, err
	}
	c := r.Container
	st := ContainerState{Published: map[int]string{}}
	if c.State != nil {
		st.Running, st.Restarting, st.Status, st.ExitCode = c.State.Running, c.State.Restarting, string(c.State.Status), c.State.ExitCode
		if c.State.Health != nil {
			st.Health = string(c.State.Health.Status)
		}
	}
	if c.HostConfig != nil {
		st.CapAdd = c.HostConfig.CapAdd
	}
	if c.Config != nil {
		st.User = c.Config.User
	}
	if c.NetworkSettings != nil {
		for port, binds := range c.NetworkSettings.Ports {
			for _, b := range binds {
				if b.HostPort != "" {
					st.Published[int(port.Num())] = netipJoin(b.HostIP, b.HostPort)
					break
				}
			}
		}
	}
	return st, nil
}

func netipJoin(ip netip.Addr, port string) string {
	if ip.Is6() {
		return "[" + ip.String() + "]:" + port
	}
	return ip.String() + ":" + port
}

func (d *dockerEngine) Wait(ctx context.Context, id string) (int, error) {
	w := d.c.ContainerWait(ctx, id, client.ContainerWaitOptions{Condition: container.WaitConditionNotRunning})
	select {
	case r := <-w.Result:
		if r.Error != nil && r.Error.Message != "" {
			return int(r.StatusCode), errors.New(r.Error.Message)
		}
		return int(r.StatusCode), nil
	case err := <-w.Error:
		return -1, err
	}
}

func (d *dockerEngine) Logs(ctx context.Context, id string, tail int) (string, error) {
	opts := client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true}
	if tail > 0 {
		opts.Tail = strconv.Itoa(tail)
	}
	r, err := d.c.ContainerLogs(ctx, id, opts)
	if err != nil {
		return "", err
	}
	defer r.Close()
	var out bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &out, r); err != nil && !errors.Is(err, io.EOF) {
		return out.String(), err
	}
	return out.String(), nil
}

func (d *dockerEngine) StopAndRemove(ctx context.Context, id string) error {
	timeout := 10
	if _, err := d.c.ContainerStop(ctx, id, client.ContainerStopOptions{Timeout: &timeout}); err != nil && !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("stop %s: %w", id, err)
	}
	return d.remove(ctx, id)
}

// remove removes a container and any volume Docker made for it alone (one its
// image declares); a named volume stays.
func (d *dockerEngine) remove(ctx context.Context, id string) error {
	if _, err := d.c.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); err != nil && !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("remove %s: %w", id, err)
	}
	return nil
}

func (d *dockerEngine) Containers(ctx context.Context, labels map[string]string) ([]Resource, error) {
	r, err := d.c.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters(labels)})
	if err != nil {
		return nil, err
	}
	var out []Resource
	for _, c := range r.Items {
		name := c.ID
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		out = append(out, Resource{ID: c.ID, Name: name, Labels: c.Labels})
	}
	return out, nil
}

// resources is a service's caps as Docker's: swap is held to the memory cap,
// so the cap is all the memory the container gets.
func resources(svc Service) container.Resources {
	return container.Resources{
		NanoCPUs:   int64(svc.CPUs * 1e9),
		Memory:     svc.MemoryBytes,
		MemorySwap: svc.MemoryBytes,
	}
}
