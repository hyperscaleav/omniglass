package collection

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

// Before 1.0 the outpost-server messages carry no compatibility promise, so an
// outpost gets work only from a server on its own release (#3403, ADR-3403).
const (
	// ReleaseHeader carries an outpost's release on its worklist and command
	// pulls.
	ReleaseHeader = "Og-Release"
	// ServerReleaseHeader carries the server's release on an on-demand run,
	// which the server pushes, so the outpost is the one to refuse it.
	ServerReleaseHeader = "Og-Server-Release"
)

// maxReleaseLength bounds the release an outpost reports.
const maxReleaseLength = 128

// CleanRelease cuts a reported release to what is safe to store and show.
func CleanRelease(v string) string {
	v = strings.Map(func(r rune) rune {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, v)
	return v[:min(len(v), maxReleaseLength)]
}

// ReleaseRefusal is why a server on release server will not send work to an
// outpost on release outpost, or empty when it will. An outpost from before
// releases were sent names none.
func ReleaseRefusal(server, outpost string) string {
	server, outpost = CleanRelease(server), CleanRelease(outpost)
	if server == "" || server == outpost {
		return ""
	}
	if outpost == "" {
		outpost = "an unknown release"
	}
	return fmt.Sprintf("the outpost runs %s and the server runs %s: upgrade the outpost to %s", outpost, server, server)
}

// DecodeHeartbeat is the release a heartbeat names, empty when it names none
// or cannot be read: it is still a sign of life.
func DecodeHeartbeat(data []byte) string {
	var hb Heartbeat
	if json.Unmarshal(data, &hb) != nil {
		return ""
	}
	return CleanRelease(hb.Version)
}
