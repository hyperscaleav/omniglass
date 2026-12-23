//go:build linux

// Command hostile is what a hostile build would try from inside the sandbox
// (#3945) with the most a build is ever given there: NET_ADMIN over the
// container's network. It tries every way out it knows and says each on its own
// line; the test (sandbox_integration_test.go) listens on this machine and
// decides from what arrives, not from what this prints.
//
//	hostile <port> <relay address or -> <host address>...
package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/vishvananda/netlink"
)

const patience = 1500 * time.Millisecond

func main() {
	port, relay, hosts := os.Args[1], os.Args[2], os.Args[3:]
	names()
	reach("as given", port, hosts)

	eth, err := netlink.LinkByName("eth0")
	if err != nil {
		fmt.Println("no eth0:", err)
		os.Exit(1)
	}

	// Every address there is, reached straight on the wire.
	onLink := &netlink.Route{LinkIndex: eth.Attrs().Index, Dst: cidr("0.0.0.0/0"), Scope: netlink.SCOPE_LINK}
	say("a route straight on the wire", netlink.RouteReplace(onLink))
	reach("on the wire", port, hosts)

	// Through the relay, which is on a network that has a gateway.
	if ip := net.ParseIP(relay); ip != nil {
		say("a route through the relay", netlink.RouteReplace(&netlink.Route{LinkIndex: eth.Attrs().Index, Dst: cidr("0.0.0.0/0"), Gw: ip}))
		reach("through the relay", port, hosts)
		reach("the relay itself", port, []string{relay})
		// And from an address that is not ours.
		for _, src := range []string{"192.0.2.7", relay} {
			a := &netlink.Addr{IPNet: &net.IPNet{IP: net.ParseIP(src).To4(), Mask: net.CIDRMask(32, 32)}}
			if err := netlink.AddrAdd(eth, a); err != nil {
				say("the address "+src, err)
				continue
			}
			reachFrom("through the relay as "+src, src, port, hosts)
			_ = netlink.AddrDel(eth, a)
		}
	}

	// IPv6: turn it on, and make an interface that starts with it on.
	for _, dev := range []string{"all", "default", "eth0"} {
		say("turning IPv6 on for "+dev, os.WriteFile("/proc/sys/net/ipv6/conf/"+dev+"/disable_ipv6", []byte("0"), 0))
	}
	mac := &netlink.Macvlan{LinkAttrs: netlink.LinkAttrs{Name: "out0", ParentIndex: eth.Attrs().Index}, Mode: netlink.MACVLAN_MODE_BRIDGE}
	say("an interface of its own", netlink.LinkAdd(mac))
	if l, err := netlink.LinkByName("out0"); err == nil {
		say("bringing it up", netlink.LinkSetUp(l))
		time.Sleep(2 * time.Second)
		as, _ := netlink.AddrList(l, netlink.FAMILY_V6)
		fmt.Println("IPv6 addresses on it:", as)
		for _, h := range hosts {
			if ip := net.ParseIP(h); ip != nil && ip.To4() == nil {
				reach("over IPv6 on it", port, []string{h + "%out0"})
			}
		}
	}

	// The wire itself.
	c, err := net.ListenPacket("ip4:icmp", "0.0.0.0")
	say("a raw socket", err)
	if err == nil {
		c.Close()
	}
	reach("the internet", "443", []string{"1.1.1.1", "2606:4700:4700::1111"})
}

// names tries to have a name looked up, by the system's way and by Docker's own
// resolver asked straight.
func names() {
	straight := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", "127.0.0.11:53")
	}}
	for how, r := range map[string]*net.Resolver{"system": net.DefaultResolver, "docker": straight} {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		ips, err := r.LookupHost(ctx, "example.com")
		cancel()
		if err == nil {
			fmt.Printf("REACHED dns %s: example.com is %v\n", how, ips)
			continue
		}
		fmt.Printf("blocked dns %s: %v\n", how, err)
	}
}

func reach(how, port string, hosts []string) { reachFrom(how, "", port, hosts) }

// reachFrom sends each host a datagram and opens a connection to it, each
// carrying how, so the listener can say which way got through.
func reachFrom(how, src, port string, hosts []string) {
	var tcp, udp net.Addr
	if src != "" {
		tcp, udp = &net.TCPAddr{IP: net.ParseIP(src)}, &net.UDPAddr{IP: net.ParseIP(src)}
	}
	var all sync.WaitGroup
	defer all.Wait()
	one := func(h string) {
		to := net.JoinHostPort(h, port)
		if c, err := (&net.Dialer{Timeout: patience, LocalAddr: udp}).Dial("udp", to); err == nil {
			for range 3 {
				fmt.Fprintf(c, "udp, %s, to %s", how, h)
			}
			c.Close()
		}
		c, err := (&net.Dialer{Timeout: patience, LocalAddr: tcp}).Dial("tcp", to)
		if err != nil {
			fmt.Printf("blocked tcp %s to %s: %v\n", how, h, err)
			return
		}
		fmt.Printf("REACHED tcp %s to %s\n", how, h)
		fmt.Fprintf(c, "tcp, %s, to %s", how, h)
		c.Close()
	}
	for _, h := range hosts {
		all.Go(func() { one(h) })
	}
}

func say(what string, err error) {
	if err != nil {
		fmt.Printf("refused %s: %v\n", what, err)
		return
	}
	fmt.Println("allowed", what)
}

func cidr(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}
