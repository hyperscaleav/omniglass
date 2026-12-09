package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func names(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "Test" + string(rune('A'+i%26)) + strings.Repeat("x", i/26)
	}
	return out
}

// Every test lands in exactly one part, whatever the count of parts.
func TestEveryTestIsInExactlyOnePart(t *testing.T) {
	all := names(101)
	for parts := 1; parts <= 5; parts++ {
		seen := map[string]int{}
		for part := 1; part <= parts; part++ {
			got, err := Part(all, part, parts)
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range got {
				seen[n]++
			}
		}
		for _, n := range all {
			if seen[n] != 1 {
				t.Fatalf("parts=%d: %s is in %d parts", parts, n, seen[n])
			}
		}
	}
}

// Parts are the same size within one, and the split depends only on the names,
// not their order on the input.
func TestPartsAreBalancedAndOrderFree(t *testing.T) {
	all := names(10)
	sizes := []int{}
	for part := 1; part <= 3; part++ {
		got, _ := Part(all, part, 3)
		sizes = append(sizes, len(got))
	}
	if slices.Max(sizes)-slices.Min(sizes) > 1 {
		t.Fatalf("unbalanced: %v", sizes)
	}
	rev := slices.Clone(all)
	slices.Reverse(rev)
	a, _ := Part(all, 2, 3)
	b, _ := Part(rev, 2, 3)
	if !slices.Equal(a, b) {
		t.Fatalf("the split moved with the input order: %v vs %v", a, b)
	}
}

func TestPartRefusesANonsensePart(t *testing.T) {
	for _, c := range [][2]int{{0, 3}, {4, 3}, {1, 0}} {
		if _, err := Part(names(3), c[0], c[1]); err == nil {
			t.Fatalf("part %d of %d was accepted", c[0], c[1])
		}
	}
}

// The pattern runs exactly the part's top-level tests: anchored, so TestA does
// not also run TestAB, and only top-level (a subtest pattern is not needed).
func TestPatternMatchesExactlyThePart(t *testing.T) {
	re := regexp.MustCompile(Pattern([]string{"TestA", "TestB"}))
	for name, want := range map[string]bool{"TestA": true, "TestB": true, "TestAB": false, "XTestA": false} {
		if re.MatchString(name) != want {
			t.Fatalf("%s: matched %v, want %v", name, !want, want)
		}
	}
}

// An empty part (more parts than tests) runs nothing, rather than everything.
func TestAnEmptyPartRunsNothing(t *testing.T) {
	re := regexp.MustCompile(Pattern(nil))
	for _, n := range []string{"TestA", "Test", ""} {
		if re.MatchString(n) {
			t.Fatalf("the empty pattern matched %q", n)
		}
	}
}

// The input is go test -list output: test names plus Benchmark, Example and
// Fuzz entries and the trailing "ok" line; only tests are kept.
func TestParseListKeepsOnlyTests(t *testing.T) {
	in := "TestB\nTestA\nBenchmarkX\nExampleY\nFuzzZ\nok  \tgithub.com/x/y\t0.01s\n"
	if got := ParseList(strings.NewReader(in)); !slices.Equal(got, []string{"TestA", "TestB"}) {
		t.Fatalf("got %v", got)
	}
}
