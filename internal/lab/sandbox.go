package lab

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"

	"github.com/moby/moby/api/types/container"
)

// The sandbox (#3945, ADR-3945) is the lab in one sealed container: the same
// plan, run as processes beside a stock Postgres, so a change nobody has
// approved yet can be used the way a person would without reaching our keys,
// this machine or the internet. This file is its plan, and pure; sandbox_run.go
// realizes it.
//
// The binary being tried is untrusted, and its outpost holds NET_ADMIN over the
// container's own network. So nothing here rests on that binary behaving: what
// keeps it in is what Docker gives the container, and the relay, neither of
// which it can change.

// Digests of the two images the sandbox runs, both official Docker images.
// Neither is ever the image being tried: only the binary is taken out of that.
const (
	// SandboxImage is the lab's own Postgres, held to one build.
	SandboxImage = PostgresImage + "@sha256:5bf055c7e002b432aea71501b03b09c53097f68e4456a87529efb48637fae579"
	// RelayImage passes the console's port through to the host.
	RelayImage = "haproxy:3.2-alpine@sha256:b0277d2d1dd31051fc74fe5f81b3ed1c9df10046b43a5ec3cf7eb3ce1e7a7d62"
	// SandboxMinAPI is the oldest Docker Engine API the seal is made with: 28.0,
	// the first whose isolated networks keep IPv6 off the host's side.
	SandboxMinAPI = "1.48"
)

const (
	sandboxService = "sandbox"
	relayService   = "relay"

	// binaryDir is where the binary being tried is put, and ImageBinary where
	// the product image keeps it.
	binaryDir   = "/opt/omniglass"
	ImageBinary = "/omniglass"
	spoolDir    = "/var/spool/omniglass"

	// SandboxUser is who the server, the seed and every command run in the
	// sandbox run as (user and group, as docker exec takes them): the product
	// image's own nonroot. The outpost has a user of its own, so no other process
	// shares the one that holds NET_ADMIN.
	SandboxUser    = "65532:65532"
	sandboxApp     = "65532"
	sandboxOutpost = "65533"
	sandboxPG      = "999"

	// The sandbox's limits, for a throwaway lab of the learner's size, which was
	// measured to start near 550 MiB and grow about 10 MiB a minute (#3945).
	// Everything it writes is in memory, so the memory limit is its disk limit.
	SandboxMemory = 3 << 30
	SandboxCPUs   = 4
	SandboxPids   = 1024
	sandboxWALMiB = 512
	// SandboxBuffersMiB is the shared buffers of a database that size.
	SandboxBuffersMiB = 128
)

// Confinement is what is taken away from a container, past Docker's defaults.
type Confinement struct {
	// ReadOnly makes the image's own files read only, so what the container
	// writes goes to Tmpfs, whose sizes bound it.
	ReadOnly bool
	Tmpfs    map[string]string
	// Pids caps its processes and threads together.
	Pids int64
	// Init runs a reaper as the first process.
	Init bool
	// Hosts are names it resolves without asking anyone, as name:address.
	Hosts []string
}

// apply puts the confinement on a container. Every one drops all capabilities
// but those its service adds, can gain none, and keeps a bounded log on the
// host.
func (c *Confinement) apply(h *container.HostConfig) {
	h.CapDrop = []string{"ALL"}
	h.SecurityOpt = []string{"no-new-privileges"}
	h.ReadonlyRootfs = c.ReadOnly
	h.Tmpfs = c.Tmpfs
	h.PidsLimit = &c.Pids
	h.Init = &c.Init
	h.ExtraHosts = c.Hosts
	// No swap past the memory limit, so what it writes stays inside it.
	h.MemorySwap = h.Memory
	h.LogConfig = container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "10m", "max-file": "2"}}
}

// noWayOut are the network settings both containers are held to. A container
// forwards packets when its host does, which would make the relay a router for
// the sandbox; and IPv6 is off for interfaces not made yet too, since NET_ADMIN
// can make one.
func noWayOut() map[string]string {
	return map[string]string{
		"net.ipv4.ip_forward":                "0",
		"net.ipv6.conf.all.disable_ipv6":     "1",
		"net.ipv6.conf.default.disable_ipv6": "1",
	}
}

// Sandbox is a lab plan's sealed form: one container for every process, the
// relay, and the networks they are on.
type Sandbox struct {
	Box, Relay Service
	// Sealed is the network the sandbox is on, with no way out and no address
	// of the host's on it. Front is the relay's alone, to publish its port.
	Sealed, Front Network
}

//go:embed sandbox.sh
var sandboxSupervisor string

// Sandboxed is the plan with every service a process of one sealed container.
// The services' commands and settings are used as they are, so the sandbox
// cannot start anything lab run does not. Pure: the receiver is unchanged.
func (s Spec) Sandboxed() (Spec, error) {
	switch {
	case !s.Ephemeral:
		return Spec{}, fmt.Errorf("lab: a sandbox keeps nothing, so its plan is a throwaway lab's")
	case len(s.Outposts) != 1:
		return Spec{}, fmt.Errorf("lab: a sandbox runs one outpost, for outposts sharing a loopback overwrite each other's faults; the plan has %d", len(s.Outposts))
	case s.IdP.Name != "":
		return Spec{}, fmt.Errorf("lab: a sandbox runs no identity provider")
	case s.Server.Publish == nil || !strings.HasPrefix(s.Server.Publish.HostIP, "127."):
		return Spec{}, fmt.Errorf("lab: a sandbox's console is published on this machine's loopback alone")
	}
	labels := func(service string) map[string]string {
		l := map[string]string{}
		for k, v := range s.Server.Labels {
			l[k] = v
		}
		l[LabelComposeService] = service
		return l
	}
	network := func(key string) map[string]string {
		l := map[string]string{}
		for k, v := range s.NetworkLabels {
			l[k] = v
		}
		l[LabelComposeNetwork] = key
		return l
	}
	sb := &Sandbox{
		Sealed: Network{
			Name: s.Project + "_sealed", Labels: network("sealed"), Internal: true, IPv6: true,
			Options: map[string]string{
				"com.docker.network.bridge.inhibit_ipv4": "true",
				// IPv6 is asked for so that isolated applies to it: that turns it off
				// on the host's side, where it is otherwise on, with an address any
				// container on the network can reach. The containers turn their own off.
				"com.docker.network.bridge.gateway_mode_ipv6": "isolated",
			},
		},
		Front: Network{
			Name: s.Project + "_front", Labels: network("front"),
			// Publishing a port needs no masquerade, and without it the relay has no
			// way to the internet to lend.
			Options: map[string]string{"com.docker.network.bridge.enable_ip_masquerade": "false"},
		},
	}
	sysctls := noWayOut()
	for k, v := range s.Outposts[0].Sysctls {
		sysctls[k] = v
	}
	// The simulated devices answer on their real ports, and nothing here is root.
	sysctls["net.ipv4.ip_unprivileged_port_start"] = "0"
	owned := func(uid string, more ...string) string {
		return strings.Join(append([]string{"uid=" + uid, "gid=" + uid, "mode=0755"}, more...), ",")
	}
	sb.Box = Service{
		Name: sandboxService, Container: s.Project + "-sandbox-1", Image: SandboxImage,
		Entrypoint: []string{"bash", "-c", sandboxScript(s), sandboxService},
		// What a command run in it starts from: the CLI on its path, pointed at
		// the server beside it.
		Env: []string{"PATH=" + sandboxPath, "HOME=/tmp", "OMNIGLASS_SERVER=" + ServerURL},
		// Root only to hand each process its own user, and NET_ADMIN only to hand
		// to the outpost.
		User: "0:0", CapAdd: []string{"SETUID", "SETGID", "NET_ADMIN"},
		Sysctls: sysctls, Labels: labels(sandboxService),
		Aliases: []string{s.Server.Name},
		CPUs:    SandboxCPUs, MemoryBytes: SandboxMemory,
		Confine: &Confinement{
			ReadOnly: true, Pids: SandboxPids, Init: true,
			// The plan's own addresses, all this container.
			Hosts: []string{s.DB.Name + ":127.0.0.1", s.Server.Name + ":127.0.0.1"},
			Tmpfs: map[string]string{
				binaryDir:             "exec,mode=0755,size=512m",
				pgDataDir:             owned(sandboxPG, "size=2g"),
				"/var/run/postgresql": owned(sandboxPG, "size=16m"),
				dataDir:               owned(sandboxApp, "size=512m"),
				spoolDir:              owned(sandboxOutpost, "size=256m"),
				"/tmp":                "mode=1777,size=256m",
			},
		},
		Role: "The app, its database and its simulated devices, each a process with a user of its own, on a network with no way out.",
	}
	publish := *s.Server.Publish
	sb.Relay = Service{
		Name: relayService, Container: s.Project + "-relay-1", Image: RelayImage,
		Entrypoint: []string{"sh", "-c", `printf '%s' "$` + relayConfigEnv + `" > /tmp/haproxy.cfg && exec haproxy -f /tmp/haproxy.cfg`},
		Env:        []string{relayConfigEnv + "=" + relayConfig(sandboxService, consolePort)},
		Sysctls:    noWayOut(), Labels: labels(relayService),
		AlsoOn: []string{sb.Sealed.Name}, Publish: &publish,
		CPUs: 1, MemoryBytes: 128 << 20,
		Confine: &Confinement{ReadOnly: true, Pids: 64, Tmpfs: map[string]string{"/tmp": "mode=1777,size=1m"}},
		Role:    "Passes the console's port from this machine to the sandbox and nothing else. A fixed image that runs nothing of the change being tried.",
	}
	for _, p := range []*Service{&sb.Box, &sb.Relay} {
		p.Labels[LabelComposeHash] = configHash(*p)
	}
	s.Sandbox, s.Network, s.Volumes = sb, sb.Sealed.Name, nil
	return s, nil
}

const relayConfigEnv = "RELAY_CONFIG"

// relayConfig is HAProxy passing one port to one address, both fixed, so there
// is nothing a client on either side can ask it for.
func relayConfig(to string, port int) string {
	p := strconv.Itoa(port)
	return `global
  maxconn 256
defaults
  mode tcp
  timeout connect 5s
  timeout client 1h
  timeout server 1h
listen console
  bind 0.0.0.0:` + p + `
  server console ` + to + `:` + p + `
`
}

// sandboxPath is the PATH of everything in the sandbox: the binary's folder,
// then the Postgres image's own.
const sandboxPath = binaryDir + ":/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/usr/lib/postgresql/18/bin"

// sandboxScript is the supervisor followed by the plan's own processes in the
// order lab run starts their containers.
func sandboxScript(s Spec) string {
	var b strings.Builder
	b.WriteString(sandboxSupervisor)
	line := func(words ...string) {
		for i, w := range words {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(shellQuote(w))
		}
		b.WriteByte('\n')
	}
	app := func(verb, uid, caps string, svc Service, more ...string) {
		words := append([]string{verb, svc.Name, uid, caps, "env", "-i", "PATH=" + sandboxPath, "HOME=/tmp"}, svc.Env...)
		words = append(append(words, more...), binaryDir+"/omniglass")
		line(append(words, svc.Cmd...)...)
	}
	db := append([]string{"start", s.DB.Name, sandboxPG, "", "env"}, s.DB.Env...)
	db = append(append(db, "docker-entrypoint.sh"), s.DB.Cmd...)
	// Inside its own memory, and for this container alone.
	line(append(db, "-c", "max_wal_size="+strconv.Itoa(sandboxWALMiB)+"MB", "-c", "listen_addresses=127.0.0.1")...)
	line("await", "the database", "pg_isready", "-h", "127.0.0.1", "-U", "omniglass", "-d", "omniglass")
	app("once", sandboxApp, "", s.Seed)
	app("start", sandboxApp, "", s.Server)
	line("await", "the server", "listening", strconv.Itoa(consolePort))
	app("start", sandboxOutpost, ",+net_admin", s.Outposts[0], "OMNIGLASS_OUTPOST_SPOOL_DIR="+spoolDir)
	line("keep")
	return b.String()
}

// shellQuote is a word a shell reads back as it is.
func shellQuote(w string) string { return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'" }
