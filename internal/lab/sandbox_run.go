package lab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// checkSandboxHost refuses a Docker that cannot make the seal or has not the
// memory, before anything is created, and holds the CPU limit to what is there.
func (r *Runner) checkSandboxHost(ctx context.Context, sb *Sandbox) error {
	info, err := r.Engine.Ping(ctx)
	if err != nil {
		return err
	}
	if !apiAtLeast(info.APIVersion, SandboxMinAPI) {
		return &PreflightError{
			Cause: fmt.Sprintf("This Docker is too old to seal a sandbox: it speaks Engine API %s, and a network that keeps IPv6 off this machine's side needs %s (Docker 28).", info.APIVersion, SandboxMinAPI),
			Fix:   "update Docker, then run the sandbox again.",
		}
	}
	host, err := r.Engine.Resources(ctx)
	if err != nil {
		return err
	}
	if host.MemBytes < sb.Box.MemoryBytes {
		return &PreflightError{
			Cause: fmt.Sprintf("The sandbox may use up to %s of memory, and this Docker host has %s.", FormatMiB(float64(sb.Box.MemoryBytes)/(1<<20)), FormatMiB(float64(host.MemBytes)/(1<<20))),
			Fix:   "run it on a machine with more memory, or give Docker more.",
		}
	}
	sb.Box.CPUs = min(sb.Box.CPUs, float64(host.CPUs))
	return nil
}

// apiAtLeast reports whether a Docker API version, major.minor, is at least
// want. One that does not read as a version is not.
func apiAtLeast(have, want string) bool {
	parse := func(v string) (major, minor int, ok bool) {
		a, b, found := strings.Cut(v, ".")
		major, err1 := strconv.Atoi(a)
		minor, err2 := strconv.Atoi(b)
		return major, minor, found && err1 == nil && err2 == nil
	}
	hMajor, hMinor, ok := parse(have)
	wMajor, wMinor, _ := parse(want)
	return ok && (hMajor > wMajor || hMajor == wMajor && hMinor >= wMinor)
}

// DropsUnroutable refuses a Linux machine that would take packets from a bridge
// it has no address on (reverse path filtering off everywhere the bridge looks).
// The sandbox holds NET_ADMIN on its own network, so it can address this
// machine there: nothing it sends could be answered, but a datagram would
// arrive. When the bridge is not on this machine (Docker runs in a VM or on
// another machine), there is nothing here to read and known is false.
func DropsUnroutable(bridge string) (known bool, err error) {
	return dropsUnroutable("/proc/sys/net/ipv4/conf", bridge)
}

// dropsUnroutable reads the filter under conf, for a few seconds when it reads
// off: a machine that sets it on every new interface does so a moment after the
// interface appears.
func dropsUnroutable(conf, bridge string) (known bool, err error) {
	deadline := time.Now().Add(filterSettles)
	for {
		known, err = readUnroutable(conf, bridge)
		if err == nil || time.Now().After(deadline) {
			return known, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

const filterSettles = 2 * time.Second

func readUnroutable(conf, bridge string) (known bool, err error) {
	for _, name := range []string{bridge, "all"} {
		b, err := os.ReadFile(filepath.Join(conf, name, "rp_filter"))
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("read this machine's reverse path filter: %w", err)
		}
		if strings.TrimSpace(string(b)) != "0" {
			return true, nil
		}
	}
	return true, &PreflightError{
		Cause: "This machine takes packets from networks it has no address on (reverse path filtering is off), so a sandbox could send it datagrams.",
		Fix:   "turn the filter on with `sudo sysctl -w net.ipv4.conf.all.rp_filter=2`, then run the sandbox again.",
	}
}

// waryClient is a client for a server that is not trusted: it follows no
// redirect, which would have this machine send the server's request for it to
// an address the server cannot reach, and reads no more of an answer than a
// lab's could be.
func waryClient(c *http.Client) *http.Client {
	next := c.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	return &http.Client{Timeout: c.Timeout, Transport: waryTransport{next}}
}

const waryBody = 32 << 20

type waryTransport struct{ next http.RoundTripper }

func (t waryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 == 3 {
		resp.Body.Close()
		return nil, fmt.Errorf("the sandbox answered %s with a redirect, which is not followed", req.URL.Path)
	}
	resp.Status = printable(resp.Status)
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.LimitReader(resp.Body, waryBody), resp.Body}
	return resp, nil
}

// bridgeName is the interface Docker gives a bridge network with no name of its
// own.
func bridgeName(networkID string) string { return "br-" + networkID[:min(12, len(networkID))] }

// upSandbox brings the sandboxed plan up: the networks, the container, the
// binary taken out of the image being tried and handed to it, the relay, then
// the same readiness a lab of the same plan waits for.
func (r *Runner) upSandbox(ctx context.Context, spec Spec, cfg Config, stage *string) (_ *Lab, err error) {
	sb := spec.Sandbox
	lab := &Lab{Spec: spec, ids: map[string]string{}, guarded: []string{sandboxService, relayService}}
	defer func() {
		if err != nil && lab.lifeline != nil {
			_ = lab.lifeline.Close()
		}
	}()
	*stage = "pulling the images"
	imageID, err := r.images(ctx, cfg.Image, sb.Box.Image, sb.Relay.Image)
	if err != nil {
		return nil, err
	}

	*stage = "sealing the network"
	sealed, err := r.Engine.CreateNetwork(ctx, sb.Sealed)
	if err != nil {
		return nil, fmt.Errorf("create the sealed network %s: %w", sb.Sealed.Name, err)
	}
	known, err := r.DropsUnroutable(bridgeName(sealed))
	if err != nil {
		return nil, err
	}
	if !known {
		r.step("warning", "Docker is in a virtual machine or on another machine, so whether that machine drops what the sandbox may send it could not be checked")
	}
	if _, err := r.Engine.CreateNetwork(ctx, sb.Front); err != nil {
		return nil, fmt.Errorf("create the network %s: %w", sb.Front.Name, err)
	}
	r.step("network", sb.Sealed.Name+" (no way out; only the relay publishes a port)")

	*stage = "handing the binary to the sandbox"
	labels := map[string]string{}
	for k, v := range sb.Box.Labels {
		if k != LabelComposeService {
			labels[k] = v
		}
	}
	size, binary, err := r.Engine.ImageFile(ctx, imageID, ImageBinary, labels)
	if err != nil {
		return nil, err
	}
	box := sb.Box
	box.Cmd = []string{strconv.FormatInt(size, 10)}
	id, stdin, err := r.Engine.RunAttached(ctx, box, sb.Sealed.Name)
	lab.ids[sandboxService], lab.lifeline = id, stdin
	if err == nil {
		_, err = io.Copy(stdin, binary)
	}
	if err = errors.Join(err, binary.Close()); err != nil {
		return nil, r.withLogs(ctx, fmt.Errorf("start the sandbox: %w", err), sandboxService, id)
	}
	r.step("sandbox", fmt.Sprintf("the image's binary (%s) in a stock Postgres container, its processes unprivileged", FormatMiB(float64(size)/(1<<20))))

	*stage = "waiting for the server"
	if lab.ids[relayService], err = r.Engine.RunContainer(ctx, sb.Relay, sb.Front.Name); err != nil {
		return nil, fmt.Errorf("start the relay: %w", err)
	}
	if err := r.waitConsole(ctx, lab, relayService, sandboxService); err != nil {
		return nil, err
	}
	client, err := r.proveLogin(ctx, lab)
	if err != nil {
		return nil, r.withLogs(ctx, err, sandboxService, id)
	}
	if lab.token, err = readyToken(ctx, lab); err != nil {
		return nil, err
	}
	// It is printed in a command to paste, and the server that made it is not
	// trusted.
	if !plainToken.MatchString(lab.token) {
		return nil, errors.New("the sandbox's server made a token that does not read as one")
	}
	// The one outpost serves every site, in the sandbox with the rest.
	lab.OutpostRunning, lab.ids[spec.Outposts[0].Name] = true, id
	*stage = "waiting for the sites"
	if err := r.waitSites(ctx, lab, client, cfg); err != nil {
		return nil, err
	}
	return lab, nil
}

var plainToken = regexp.MustCompile(`^[A-Za-z0-9_.=-]{1,256}$`)

// sandboxBanner is what a script's reader needs once the sandbox is up.
func (r *Runner) sandboxBanner(lab *Lab) {
	user, password := Login(lab.Spec)
	box := lab.Spec.Sandbox.Box.Container
	r.say("")
	r.say("The sandbox is ready (it took %s).", lab.Took)
	r.say("")
	r.say("  Console    %s", lab.ConsoleURL)
	r.say("  Sign in    user %s, password %s", user, password)
	r.say("  Run in it  docker exec --user %s -e OMNIGLASS_TOKEN=%s %s omniglass system list", SandboxUser, lab.token, box)
	r.say("  Its logs   docker logs %s", box)
	r.say("  Stop it    press Ctrl-C here. Everything it made goes with it.")
	r.say("")
	r.say("The image's code is sealed in, but not vetted: what the console shows and answers is that code's word.")
}

// withSandboxLogs adds what the sandbox said to an error, once.
func (r *Runner) withSandboxLogs(ctx context.Context, err error, id string) error {
	const said = "The sandbox's last log lines:"
	if strings.Contains(err.Error(), said) {
		return err
	}
	logs, lerr := r.Engine.Logs(context.WithoutCancel(ctx), id, 1000)
	if lines := sandboxSaid(logs); lerr == nil && lines != "" {
		return fmt.Errorf("%w\n%s\n%s", err, said, indent(lines))
	}
	return err
}

var sandboxStopped = regexp.MustCompile(`^sandbox: the (\S+) (?:failed|stopped) `)

// sandboxSaid is what in a sandbox's log explains an end: the last lines of the
// process that stopped and the supervisor's own, or the last lines of all when
// none did.
func sandboxSaid(logs string) string {
	const keep = 20
	var lines []string
	for _, l := range strings.Split(logs, "\n") {
		if l = printable(l); strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		m := sandboxStopped.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		var own []string
		for _, l := range lines {
			if strings.HasPrefix(l, m[1]+": ") {
				own = append(own, l)
			}
		}
		lines = append(own, lines[i])
		break
	}
	return strings.Join(lines[max(0, len(lines)-keep):], "\n")
}

// printable is text the code being tried wrote, without what would act on a
// terminal. Lines and tabs stay.
func printable(s string) string {
	return strings.Map(func(c rune) rune {
		if c != '\n' && c != '\t' && !unicode.IsPrint(c) {
			return -1
		}
		return c
	}, s)
}
