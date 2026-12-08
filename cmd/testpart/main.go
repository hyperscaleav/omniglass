// Command testpart splits one package's tests into equal parts, so CI can run
// a slow package on several runners at once (#3374). It reads go test -list
// output on stdin and prints a -run pattern for one part:
//
//	go test -list '.*' ./internal/storage | go run ./cmd/testpart 2 3
//
// prints the pattern for part 2 of 3. The tests are sorted and dealt out in
// turn, so every test is in exactly one part, the parts differ in size by at
// most one, and the split depends only on the tests' names. The list is read
// when the job runs, so a new test joins a part on its own.
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ParseList returns the test names in go test -list output, sorted: the lines
// that start with Test, without benchmarks, examples, fuzz targets or the
// package's trailing status line.
func ParseList(r io.Reader) []string {
	var out []string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "Test") && !strings.ContainsAny(line, " \t") {
			out = append(out, line)
		}
	}
	slices.Sort(out)
	return out
}

// Part returns the tests in part (1-based) of parts: the sorted names, dealt
// out in turn.
func Part(names []string, part, parts int) ([]string, error) {
	if parts < 1 || part < 1 || part > parts {
		return nil, fmt.Errorf("part %d of %d: want 1 <= part <= parts", part, parts)
	}
	sorted := slices.Clone(names)
	slices.Sort(sorted)
	var out []string
	for i, n := range sorted {
		if i%parts == part-1 {
			out = append(out, n)
		}
	}
	return out, nil
}

// Pattern is a go test -run pattern matching exactly these top-level tests.
// With none it matches nothing, so an empty part runs no test rather than all.
func Pattern(names []string) string {
	if len(names) == 0 {
		return "^$NONE^"
	}
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = regexp.QuoteMeta(n)
	}
	return "^(" + strings.Join(quoted, "|") + ")$"
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: go test -list '.*' <pkg> | testpart <part> <parts>")
		os.Exit(2)
	}
	part, err1 := strconv.Atoi(os.Args[1])
	parts, err2 := strconv.Atoi(os.Args[2])
	if err1 != nil || err2 != nil {
		fmt.Fprintln(os.Stderr, "testpart: part and parts are whole numbers")
		os.Exit(2)
	}
	names := ParseList(os.Stdin)
	if len(names) == 0 {
		fmt.Fprintln(os.Stderr, "testpart: the list names no tests (is the package right?)")
		os.Exit(1)
	}
	got, err := Part(names, part, parts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "testpart:", err)
		os.Exit(2)
	}
	fmt.Println(Pattern(got))
}
