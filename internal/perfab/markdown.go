package perfab

import (
	"fmt"
	"strings"
)

// Markdown renders the comparison: a table a point, each figure with the base
// and head means, the difference and the smallest change the run could detect beside it.
func Markdown(r Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Performance comparison\n\nBase `%s`, head `%s`, %d repeat(s) each.\n\n", r.Base, r.Head, r.Repeats)
	fmt.Fprintf(&b, "Noise: each difference has a 99%% Welch t interval from the repeats. A difference whose interval excludes zero is marked outside noise; otherwise it reads as no change. \"Smallest detectable\" is the interval's half-width: the smallest change this run could tell from no change. A difference under 1%% is never marked. With one repeat on either side there is no interval and nothing is marked.\n\n")
	fmt.Fprintf(&b, "Figures outside noise: %d of %d compared. At 99%% about %.1f are expected by chance alone when nothing changed.\n\n", r.OutsideNoise(), r.Compared, r.ExpectedByChance)
	fmt.Fprintf(&b, "Reference evaluator: %s\n\n", r.ReferenceCheck)
	for _, m := range r.ReferenceMatch {
		fmt.Fprintf(&b, "- `%s`: %s", m.Ref, m.Result)
		if m.Reason != "" {
			fmt.Fprintf(&b, " (%s)", m.Reason)
		}
		b.WriteString("\n")
	}
	if len(r.ReferenceMatch) > 0 {
		b.WriteString("\n")
	}
	for _, p := range r.Points {
		fmt.Fprintf(&b, "## %d systems\n\n", p.Systems)
		fmt.Fprintf(&b, "Held: base %v, head %v. Unresolved outcomes (most of any repeat): base %d, head %d.\n\n", p.BaseHeld, p.HeadHeld, p.BaseUnresolved, p.HeadUnresolved)
		for _, n := range p.Notes {
			fmt.Fprintf(&b, "- %s\n", n)
		}
		if len(p.Figures) == 0 {
			continue
		}
		b.WriteString("| Figure | Base | Head | Difference | Smallest detectable | |\n|---|---:|---:|---:|---:|---|\n")
		group := ""
		for _, f := range p.Figures {
			if f.Group != group {
				group = f.Group
				fmt.Fprintf(&b, "| **%s** | | | | | |\n", group)
			}
			band, mark := "n/a (one repeat)", ""
			if f.NoiseKnown {
				band = num(f.Detectable)
				if f.Outside {
					mark = "outside noise"
				} else {
					mark = "no change"
				}
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s (%s) | %s | %s |\n", f.Name, num(f.Base.Mean), num(f.Head.Mean), signed(f.Diff), pct(f), band, mark)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func num(v float64) string {
	switch {
	case v == 0:
		return "0"
	case v == float64(int64(v)) || v >= 100 || v <= -100:
		return fmt.Sprintf("%.0f", v)
	case v >= 1 || v <= -1:
		return fmt.Sprintf("%.2f", v)
	}
	return fmt.Sprintf("%.3g", v)
}

func signed(v float64) string {
	if v > 0 {
		return "+" + num(v)
	}
	return num(v)
}

func pct(f Figure) string {
	if f.Base.Mean == 0 {
		return "n/a"
	}
	if f.Pct > 0 {
		return fmt.Sprintf("+%.1f%%", f.Pct)
	}
	return fmt.Sprintf("%.1f%%", f.Pct)
}
