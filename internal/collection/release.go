package collection

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// Before 1.0 the outpost-server messages carry no compatibility promise, so an
// outpost gets work only from a server on its own release (#3403, ADR-3403).
// ReleaseHeader carries an outpost's release on its worklist and command pulls.
const ReleaseHeader = "Og-Release"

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
	// The release image is stamped v0.2.0 and the release binary 0.2.0.
	if server == "" || strings.TrimPrefix(server, "v") == strings.TrimPrefix(outpost, "v") {
		return ""
	}
	if outpost == "" {
		outpost = "an unknown release"
	}
	return fmt.Sprintf("the outpost runs %s and the server runs %s: update the outpost to %s. Until then it gets no work and none of its data is saved", outpost, server, server)
}

// releaseTag matches a tagged release, with or without its leading v.
var releaseTag = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$`)

// ReleaseURL is the page to download a tagged release from, or empty for a
// development build, which has none.
func ReleaseURL(release string) string {
	if !releaseTag.MatchString(release) {
		return ""
	}
	return "https://github.com/hyperscaleav/omniglass/releases/tag/v" + strings.TrimPrefix(release, "v")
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
