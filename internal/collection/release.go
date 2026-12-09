package collection

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Before 1.0 the outpost-server messages carry no compatibility promise, so an
// outpost gets work only from a server on its own release (#3403, ADR-3403).
// ReleaseHeader carries an outpost's release on its worklist and command pulls.
const ReleaseHeader = "Og-Release"

// ServerReleaseHeader carries the server's release on each worklist reply, so
// the outpost tells for itself whether the two work together.
const ServerReleaseHeader = "Og-Server-Release"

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

// Compatible reports whether an outpost on release outpost works with a server
// on release server: the one rule both sides apply (#3403, ADR-3403). Two
// tagged releases work together when compatibleLine says their lines match; a
// development build (a commit, not a tag) matches only itself. A server given
// no release (a test's) checks nothing, and an outpost that names none is
// taken to be too old.
func Compatible(server, outpost string) bool {
	server, outpost = CleanRelease(server), CleanRelease(outpost)
	if server == "" {
		return true
	}
	s, sok := releaseLine(server)
	o, ook := releaseLine(outpost)
	if sok && ook {
		return compatibleLine(s, o)
	}
	return strings.TrimPrefix(server, "v") == strings.TrimPrefix(outpost, "v")
}

// ReleaseDiffers reports whether an outpost works with the server but runs a
// different version of it (a patch apart, before 1.0): not a problem today,
// and worth a warning so it is updated before the next one is.
func ReleaseDiffers(server, outpost string) bool {
	server, outpost = CleanRelease(server), CleanRelease(outpost)
	if server == "" || outpost == "" || !Compatible(server, outpost) {
		return false
	}
	return strings.TrimPrefix(server, "v") != strings.TrimPrefix(outpost, "v")
}

// line is a tagged release's major and minor version.
type line struct{ major, minor int }

// compatibleLine is the compatibility policy. Before 1.0 the messages between
// server and outpost may change in any minor release, so major and minor must
// match and only the patch may differ. A promise that only a major release
// breaks them is this one function changed.
func compatibleLine(server, outpost line) bool { return server == outpost }

// releaseLine reads a tagged release's line, false for a development build.
func releaseLine(release string) (line, bool) {
	m := releaseTag.FindStringSubmatch(release)
	if m == nil {
		return line{}, false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return line{major, minor}, true
}

// ReleaseRefusal is why the server will not work with an outpost on release
// outpost, or empty when it will. An outpost from before releases were sent
// names none.
func ReleaseRefusal(server, outpost string) string {
	if Compatible(server, outpost) {
		return ""
	}
	server, outpost = CleanRelease(server), CleanRelease(outpost)
	if outpost == "" {
		outpost = "an unknown version"
	}
	return fmt.Sprintf("the outpost runs %s, which does not work with the server's %s: update the outpost to %s. Until then the server accepts none of its data, and the outpost holds it", outpost, server, server)
}

// releaseTag matches a tagged release, with or without its leading v.
var releaseTag = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.[0-9]+(-[0-9A-Za-z.]+)?$`)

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
