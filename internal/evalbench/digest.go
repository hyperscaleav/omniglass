package evalbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The correctness digest: what the rules left behind at the run's end,
// read by name (never by id, which differ between databases) and with no
// timestamp (a candidate that acts a tick later is not wrong for it), in a
// fixed order, hashed. A candidate's digest must equal candidate 1's on the
// same input: one that drops work (an alarm never raised, a calc output
// never computed) differs.

// digestSections are the sections and the query each reads; every query
// returns text columns, ordered.
var digestSections = []struct{ name, sql string }{
	{"alarms", `select a.owner_kind, coalesce(c.name, s.name, ''), coalesce(cr.name, sr.name, ''), a.severity,
			case when a.cleared_at is null then 'open' else 'cleared' end, count(*)::text
		from alarm a left join component c on c.id = a.component_id left join system s on s.id = a.system_id
		left join component_event_rule cr on cr.id = a.raised_by_rule_id left join system_event_rule sr on sr.id = a.system_event_rule_id
		group by 1, 2, 3, 4, 5 order by 1, 2, 3, 4, 5`},
	{"events", `select e.owner_kind, coalesce(c.name, s.name, l.name, ''), coalesce(t.name, ''), e.instance, coalesce(e.source_rule, ''),
			e.provenance, count(*)::text
		from event e left join component c on c.id = e.component_id left join system s on s.id = e.system_id
		left join location l on l.id = e.location_id left join event_type t on t.id = e.event_type_id
		group by 1, 2, 3, 4, 5, 6 order by 1, 2, 3, 4, 5, 6`},
	{"component_calc", `select r.name, c.name, coalesce(st.value::text, ''), coalesce(st.error, ''), coalesce(st.missing::text, '')
		from component_calc_rule_state st join component_calc_rule r on r.id = st.rule_id join component c on c.id = st.component_id
		order by 1, 2`},
	{"system_calc", `select r.name, s.name, coalesce(st.value::text, ''), coalesce(st.error, ''), coalesce(st.missing::text, '')
		from system_calc_rule_state st join system_calc_rule r on r.id = st.rule_id join system s on s.id = st.system_id
		order by 1, 2`},
	{"component_event_streaks", `select r.name, c.name, st.instance, st.pending
		from component_event_rule_state st join component_event_rule r on r.id = st.rule_id join component c on c.id = st.component_id
		order by 1, 2, 3`},
	{"component_event_firings", `select r.name, c.name, f.instance
		from component_event_rule_firing f join component_event_rule r on r.id = f.rule_id join component c on c.id = f.component_id
		order by 1, 2, 3`},
	{"system_event_streaks", `select r.name, s.name, st.pending, count(*)::text
		from system_event_rule_state st join system_event_rule r on r.id = st.rule_id join system s on s.id = st.system_id
		group by 1, 2, 3 order by 1, 2, 3`},
	{"system_event_firings", `select r.name, s.name, count(*)::text
		from system_event_rule_firing f join system_event_rule r on r.id = f.rule_id join system s on s.id = f.system_id
		group by 1, 2 order by 1, 2`},
}

// Digest is the hash and the rows each section hashed.
type Digest struct {
	SHA256 string         `json:"sha256"`
	Rows   map[string]int `json:"rows"`
}

// readDigest reads every section and hashes it.
func readDigest(ctx context.Context, conn *pgx.Conn) (Digest, error) {
	sections := make([][]string, len(digestSections))
	names := make([]string, len(digestSections))
	for i, sec := range digestSections {
		names[i] = sec.name
		rows, err := conn.Query(ctx, sec.sql)
		if err != nil {
			return Digest{}, fmt.Errorf("evalbench: digest %s: %w", sec.name, err)
		}
		for rows.Next() {
			vals, err := rows.Values()
			if err != nil {
				rows.Close()
				return Digest{}, err
			}
			fields := make([]string, len(vals))
			for j, v := range vals {
				fields[j] = fmt.Sprint(v)
			}
			sections[i] = append(sections[i], strings.Join(fields, "\t"))
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return Digest{}, err
		}
	}
	return hashSections(names, sections), nil
}

// hashSections hashes named sections of lines, each section headed by its
// name, so a row cannot move between sections unseen.
func hashSections(names []string, sections [][]string) Digest {
	h := sha256.New()
	d := Digest{Rows: map[string]int{}}
	for i, name := range names {
		fmt.Fprintf(h, "## %s\n", name)
		for _, line := range sections[i] {
			fmt.Fprintf(h, "%s\n", line)
		}
		d.Rows[name] = len(sections[i])
	}
	d.SHA256 = hex.EncodeToString(h.Sum(nil))
	return d
}
