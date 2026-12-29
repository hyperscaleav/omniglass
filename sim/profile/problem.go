package profile

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Problem is one mistake in a profile: the line it is on and what is wrong, in
// words its author can act on.
type Problem struct {
	File   string
	Line   int
	Reason string
}

func (p Problem) Error() string { return fmt.Sprintf("%s:%d: %s", p.File, p.Line, p.Reason) }

// Problems is every mistake found in one profile, in line order. A profile
// with any is refused whole.
type Problems []Problem

func (ps Problems) Error() string {
	lines := make([]string, len(ps))
	for i, p := range ps {
		lines[i] = p.Error()
	}
	return strings.Join(lines, "\n")
}

// report collects the mistakes in one file as it is read.
type report struct {
	file  string
	found Problems
}

// say records a mistake, once however many readers meet it.
func (r *report) say(line int, format string, args ...any) {
	p := Problem{File: r.file, Line: max(line, 1), Reason: fmt.Sprintf(format, args...)}
	for _, q := range r.found {
		if q == p {
			return
		}
	}
	r.found = append(r.found, p)
}

// err is the mistakes found, nil for none.
func (r *report) err() error {
	if len(r.found) == 0 {
		return nil
	}
	slices.SortFunc(r.found, func(a, b Problem) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Reason, b.Reason))
	})
	return r.found
}

// list writes choices the way an error offers them.
func list(words []string) string { return strings.Join(words, ", ") }
