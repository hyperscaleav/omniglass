package labfootprint

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// The schedule hop's read (#1693): each outpost's dispatcher counts, every
// report window, the runs that fell due and the runs it made, per kind the
// run produces, on its own platform component under the instance
// schedule/{kind}. The read sums them over the measured window. Its in and
// out are runs, not items: a run is one due whatever it emits.

// ScheduleCount is one kind's schedule hop over the window: the runs due and
// the runs made, summed across the outposts.
type ScheduleCount struct {
	Kind delivery.Kind
	Due  uint64
	Made uint64
}

// ScheduleQuery sums every outpost's schedule hop counts reported in (from, to],
// one `instance|due|made` a line.
func ScheduleQuery(from, to time.Time) string {
	return fmt.Sprintf(`select concat_ws('|', s.instance,
			sum(m.value) filter (where mt.name = '%[1]s'), sum(m.value) filter (where mt.name = '%[2]s'))
		from metric m
		join metric_series s on s.id = m.series_id join metric_type mt on mt.id = s.metric_type_id
		where mt.name in ('%[1]s', '%[2]s') and s.instance like 'schedule/%%'
			and s.component_id in (select platform_component_id from outpost where not built_in)
			and m.ts > to_timestamp(%[3]s) and m.ts <= to_timestamp(%[4]s)
		group by s.instance order by s.instance`,
		writerclass.DeliveryInCount, writerclass.DeliveryOutCount, epoch(from), epoch(to))
}

// ParseSchedule reads what ScheduleQuery writes, in kind order, keeping the
// schedule hop's instances alone.
func ParseSchedule(out string) ([]ScheduleCount, error) {
	byKind := map[delivery.Kind]ScheduleCount{}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(strings.TrimSpace(line), "|")
		if len(parts) != 3 {
			continue
		}
		h, k, ok := delivery.ParseHopInstance(parts[0])
		if !ok || h != delivery.Schedule {
			continue
		}
		var n [2]uint64
		for i, v := range parts[1:] {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f < 0 {
				return nil, fmt.Errorf("read a schedule count %q: not a count", line)
			}
			n[i] = uint64(math.Round(f))
		}
		c := byKind[k]
		c.Kind, c.Due, c.Made = k, c.Due+n[0], c.Made+n[1]
		byKind[k] = c
	}
	var cs []ScheduleCount
	for _, k := range delivery.Kinds {
		if c, ok := byKind[k]; ok {
			cs = append(cs, c)
		}
	}
	return cs, nil
}

// ScheduleRowsOf is one schedule row per kind with a due in the window, in
// kind order: its dues in, its runs made out, and its skipped dues the loss.
// A kind nothing fell due for has no row.
func ScheduleRowsOf(counts []ScheduleCount) []DeliveryRow {
	var rows []DeliveryRow
	for _, k := range delivery.Kinds {
		i := slices.IndexFunc(counts, func(c ScheduleCount) bool { return c.Kind == k })
		if i < 0 || counts[i].Due == 0 {
			continue
		}
		made := min(counts[i].Made, counts[i].Due)
		row := DeliveryRow{Lane: LaneOutpost, Hop: delivery.Schedule, Kind: k, In: counts[i].Due, Out: made,
			Outcomes: map[delivery.Outcome]uint64{delivery.Made: made, delivery.Skipped: counts[i].Due - made}}
		if l, ok := delivery.Loss(row.In, row.Out); ok {
			row.Loss = &l
		}
		rows = append(rows, row)
	}
	return rows
}

// WithSchedule is rows with each kind's schedule row ahead of that kind's
// other hops, as an item crosses them: lane order (#1696), then kind order,
// then hop order. The schedule rows are the outpost lane's.
func WithSchedule(schedule, rows []DeliveryRow) []DeliveryRow {
	if len(schedule) == 0 {
		return rows
	}
	var out []DeliveryRow
	for _, lane := range []DeliveryLane{LaneOutpost, LanePush} {
		for _, k := range delivery.Kinds {
			for _, set := range [][]DeliveryRow{schedule, rows} {
				for _, r := range set {
					if r.Lane == lane && r.Kind == k {
						out = append(out, r)
					}
				}
			}
		}
	}
	return out
}

// OutpostSkips is one outpost's schedule over the window (#3130): the polls that
// fell due on its endpoints, how many it skipped because the poll's last run was
// still in flight (#1634), and the rest, made. One outpost past its CPU skips
// while the fleet's sum stays small.
type OutpostSkips struct {
	Outpost string `json:"outpost"`
	Due     uint64 `json:"due"`
	Made    uint64 `json:"made"`
	Skipped uint64 `json:"skipped"`
}

// ScheduleByOutpostQuery sums each outpost's endpoint poll counts reported in
// (from, to], the dues and the skipped dues, one `outpost|due|skipped` a line.
// The schedule hop above reads skips only summed across the fleet, diluted by
// the outposts that skipped nothing; the endpoints' own due and skipped counts
// name the outpost.
func ScheduleByOutpostQuery(from, to time.Time) string {
	return fmt.Sprintf(`select concat_ws('|', o.name,
			coalesce(sum(m.value) filter (where mt.name = '%[1]s'), 0), coalesce(sum(m.value) filter (where mt.name = '%[2]s'), 0))
		from metric m
		join metric_series s on s.id = m.series_id join metric_type mt on mt.id = s.metric_type_id
		join outpost o on o.user_id = s.collector_outpost_id and not o.built_in
		where mt.name in ('%[1]s', '%[2]s')
			and m.ts > to_timestamp(%[3]s) and m.ts <= to_timestamp(%[4]s)
		group by o.name order by o.name`,
		probekeys.PollDueCount, probekeys.PollSkippedCount, epoch(from), epoch(to))
}

// ParseScheduleByOutpost reads what ScheduleByOutpostQuery writes (dues, then skipped), the outposts
// that skipped most first, then by name.
func ParseScheduleByOutpost(out string) ([]OutpostSkips, error) {
	var rows []OutpostSkips
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(strings.TrimSpace(line), "|")
		if len(parts) != 3 || parts[0] == "" {
			continue
		}
		var n [2]uint64
		for i, v := range parts[1:] {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f < 0 {
				return nil, fmt.Errorf("read an outpost's schedule count %q: not a count", line)
			}
			n[i] = uint64(math.Round(f))
		}
		r := OutpostSkips{Outpost: parts[0], Due: n[0], Skipped: min(n[1], n[0])}
		r.Made = r.Due - r.Skipped
		rows = append(rows, r)
	}
	slices.SortFunc(rows, func(a, b OutpostSkips) int {
		if a.Skipped != b.Skipped {
			return cmp.Compare(b.Skipped, a.Skipped)
		}
		return strings.Compare(a.Outpost, b.Outpost)
	})
	return rows, nil
}

// OutpostNamesQuery lists every outpost the lab has, one name a line, so the
// per-outpost schedule read can say which outposts it could not see.
func OutpostNamesQuery() string { return `select name from outpost where not built_in order by name` }

// ParseOutpostNames reads what OutpostNamesQuery writes, sorted.
func ParseOutpostNames(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if n := strings.TrimSpace(line); n != "" {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	return names
}

// skipTable is the schedule skips per outpost: how many outposts the read saw,
// each outpost that skipped due runs, worst first, with its share of its dues,
// and each outpost with no counts landed yet, named. "none" reads only when
// every outpost reported and none skipped; a read that missed any says their
// skips are unknown. A report that read no per-outpost counts prints nothing.
func (r ScaleReport) skipTable(b *strings.Builder) {
	if len(r.ScheduleOutposts) == 0 {
		return
	}
	read := map[string]bool{}
	for _, s := range r.ScheduleSkips {
		read[s.Outpost] = true
	}
	var missing []string
	for _, n := range r.ScheduleOutposts {
		if !read[n] {
			missing = append(missing, n)
		}
	}
	fmt.Fprintf(b, "%-18sskips read for %d of %d outposts\n", "schedule skips", len(r.ScheduleOutposts)-len(missing), len(r.ScheduleOutposts))
	skipped := false
	for _, s := range r.ScheduleSkips {
		if s.Skipped == 0 {
			continue
		}
		if !skipped {
			fmt.Fprintf(b, "%-18s%-9s%-9s%-9s%s\n", "", "due", "made", "skipped", "loss")
			skipped = true
		}
		fmt.Fprintf(b, "%-18s%-9d%-9d%-9d%s\n", s.Outpost, s.Due, s.Made, s.Skipped, ratio(float64(s.Skipped)/float64(s.Due)))
	}
	for _, n := range missing {
		fmt.Fprintf(b, "%-18sno counts in the window\n", n)
	}
	switch {
	case len(missing) > 0:
		fmt.Fprintf(b, "%-18sskips unknown for the %d outposts with no counts\n", "", len(missing))
	case !skipped:
		fmt.Fprintf(b, "%-18snone on any outpost\n", "")
	}
}
