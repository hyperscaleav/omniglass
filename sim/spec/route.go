package spec

import (
	"fmt"
	"regexp"
	"strings"
)

// A route's path may name a segment, {id}, which matches any one non-empty
// segment and reaches the handler in HTTPRequest.Params (#2865): a cloud API
// addresses one of many records by its id in the path (GET /rooms/{id}/devices).
// Every other segment matches itself alone.

// segmentName is a named segment's name: lowercase letters, digits and _.
var segmentName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// named reports whether a pattern segment names one, and its name.
func named(seg string) (string, bool) {
	if len(seg) > 2 && seg[0] == '{' && seg[len(seg)-1] == '}' {
		return seg[1 : len(seg)-1], true
	}
	return "", false
}

// validateSegments holds a route path's named segments to their shape: a
// whole segment, a lowercase name in braces, each name once. Pure.
func validateSegments(path string) error {
	seen := map[string]bool{}
	for _, seg := range strings.Split(path, "/") {
		name, ok := named(seg)
		if !ok {
			if strings.ContainsAny(seg, "{}") {
				return fmt.Errorf("segment %q: a named segment is a whole segment, a lowercase name in braces ({id})", seg)
			}
			continue
		}
		if !segmentName.MatchString(name) {
			return fmt.Errorf("segment %q: a named segment is a lowercase name in braces ({id})", seg)
		}
		if seen[name] {
			return fmt.Errorf("segment %q is named twice", seg)
		}
		seen[name] = true
	}
	return nil
}

// Templated reports whether a route path names a segment.
func Templated(path string) bool { return strings.Contains(path, "{") }

// MatchPath matches a request path against a route's pattern: every literal
// segment equal, every named one any non-empty segment, the same count of
// segments. It returns the named segments' values as the request wrote them.
// Pure.
func MatchPath(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	params := map[string]string{}
	for i, seg := range want {
		if name, ok := named(seg); ok {
			if got[i] == "" {
				return nil, false
			}
			params[name] = got[i]
			continue
		}
		if seg != got[i] {
			return nil, false
		}
	}
	return params, true
}
