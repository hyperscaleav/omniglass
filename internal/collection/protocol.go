package collection

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// The outpost-server protocol number (#3403, ADR-3403). It is apart from the
// release version: an outpost on an older release works as long as the server
// still speaks its number. Raise ProtocolVersion only when the messages stop
// being compatible, and raise OldestProtocolVersion only when the server stops
// answering the old ones.
const (
	ProtocolVersion       = 1
	OldestProtocolVersion = 1
)

// ProtocolHeader carries an outpost's protocol number on its worklist and
// command pulls.
const ProtocolHeader = "Og-Protocol"

// maxVersionLength bounds the release version an outpost reports.
const maxVersionLength = 64

// ProtocolRefusal is why the server will not answer an outpost speaking n,
// or empty when it will.
func ProtocolRefusal(n int) string {
	if n >= OldestProtocolVersion && n <= ProtocolVersion {
		return ""
	}
	return fmt.Sprintf("outpost protocol %d is not supported, this server speaks %d through %d: "+
		"upgrade the server first, then the outposts", n, OldestProtocolVersion, ProtocolVersion)
}

// ParseProtocolHeader reads ProtocolHeader. An outpost from before the number
// sends none and speaks 1; text that is not a number is -1, which is refused.
func ParseProtocolHeader(v string) int {
	if v == "" {
		return 1
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return -1
	}
	return n
}

// DecodeHeartbeat reads what a heartbeat says about its sender: the release
// version, cut to what is safe to store and show, and the protocol number. A
// heartbeat that says neither, or cannot be read, is still a sign of life.
func DecodeHeartbeat(data []byte) (version string, protocol int) {
	var hb Heartbeat
	if json.Unmarshal(data, &hb) != nil {
		return "", 1
	}
	version = strings.Map(func(r rune) rune {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, hb.Version)
	if len(version) > maxVersionLength {
		version = version[:maxVersionLength]
	}
	if hb.Protocol < 1 {
		return version, 1
	}
	return version, min(hb.Protocol, 1<<30)
}
