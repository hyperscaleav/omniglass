package lab

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/hyperscaleav/omniglass/internal/containerowner"
)

// pickPorts opens udp sockets the way an outpost does, on every address and a
// port the kernel picks, until there is none left to pick. Then it starts a
// simulated panel the way the simulator does, on an address of its own.
const pickPorts = `use Socket;
for (1..100) {
  socket(my $s, PF_INET, SOCK_DGRAM, 0) or die;
  bind($s, sockaddr_in(0, INADDR_ANY)) or last;
  push @held, $s;
  print "picked ", (sockaddr_in(getsockname $s))[0], "\n";
}
socket(my $panel, PF_INET, SOCK_DGRAM, 0) or die;
print bind($panel, sockaddr_in(51327, inet_aton("127.60.0.10"))) ? "panel up\n" : "panel down: $!\n";
`

// A real kernel, run with an outpost's own settings and only ten ports to pick
// from, the touch panels' three among them: it picks the other seven and never
// those three, and a panel still starts beside them (#3414).
func TestTheKernelNeverPicksASimulatedPort(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	sysctls, err := OutpostSysctls()
	if err != nil {
		t.Fatal(err)
	}
	sysctls["net.ipv4.ip_local_port_range"] = "51325 51334"
	ctx := context.Background()
	// The database's image, which every test run already has, carries perl.
	ctr, err := testcontainers.Run(ctx, PostgresImage,
		containerowner.WithOwner(),
		testcontainers.WithEntrypoint("perl", "-e", pickPorts),
		testcontainers.WithHostConfigModifier(func(h *container.HostConfig) { h.Sysctls = sysctls }),
		testcontainers.WithWaitStrategy(wait.ForExit().WithExitTimeout(time.Minute)))
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	logs, err := ctr.Logs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()
	said, err := io.ReadAll(logs)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(said)), "\n")
	slices.Sort(got)
	want := []string{"panel up", "picked 51328", "picked 51329", "picked 51330", "picked 51331", "picked 51332", "picked 51333", "picked 51334"}
	if !slices.Equal(got, want) {
		t.Fatalf("the kernel said %q, want %q", got, want)
	}
}
