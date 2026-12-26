//go:build !linux

package collection

import (
	"syscall"
	"time"
)

// limitSilence does nothing here: TCP_USER_TIMEOUT is Linux's, so a held
// connection with data waiting keeps the system's own retry limit.
func limitSilence(syscall.RawConn, time.Duration) error { return nil }
