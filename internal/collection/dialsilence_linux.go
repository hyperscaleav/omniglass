//go:build linux

package collection

import (
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// limitSilence sets TCP_USER_TIMEOUT on a socket about to connect: the kernel
// ends the connection once nothing it sent, data or keepalive probe, has been
// acknowledged for limit.
func limitSilence(c syscall.RawConn, limit time.Duration) error {
	var serr error
	if err := c.Control(func(fd uintptr) {
		serr = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_USER_TIMEOUT, int(limit.Milliseconds()))
	}); err != nil {
		return err
	}
	return serr
}
