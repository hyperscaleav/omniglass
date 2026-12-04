package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/jackc/pgx/v5"
)

// MaxInstancesPerKey is the most instances of one key a component holds
// from its tables, live and missing together (ADR-2877 point 7,
// current-best): an ended instance stops counting. Past it a complete read's
// new rows are refused and counted, never silently dropped, and the
// instances the component holds keep landing.
const MaxInstancesPerKey = 4096

// maxInstancesFaultsNamed is how many refused instances the cap's fault
// names before it counts the rest.
const maxInstancesFaultsNamed = 5

// instanceCapSQL is, for one complete read (its task $1, the rows it saw $2,
// in read order), the instances it would add past the cap $3 on any key its
// poll emits: per key, the instances the component already holds of it (a
// row not ended of any table on the component's endpoints whose poll emits
// the key) count first, and the read's new rows are admitted in read order
// until the cap. Rows admitted to the component by an earlier group of the
// same batch ($4 keys beside $5 instances, not landed yet) count as held. It
// also names the read's component, endpoint and table, and
// the digest of the rows the table's latest read refused (refusedDigest,
// empty for a table not read yet or one that refused none).
const instanceCapSQL = `with t as (
		select k.endpoint_id, k.spec->>'function' as fn, e.component, e.name as endpoint, e.driver_id
		from task k join endpoint e on e.id = k.endpoint_id where k.id = $1),
	keys as (
		select distinct x #>> '{}' as key from t join driver d on d.id = t.driver_id,
			jsonb_path_query(d.spec, '$.polls[*] ? (@.name == $f).emits[*].name', jsonb_build_object('f', t.fn)) x),
	tables as (
		select tr.endpoint_id, tr.function_name, keys.key from t
		join endpoint e2 on e2.component = t.component
		join table_read tr on tr.endpoint_id = e2.id
		join driver d2 on d2.id = e2.driver_id
		cross join keys
		where jsonb_path_exists(d2.spec, '$.polls[*] ? (@.name == $f).emits[*] ? (@.name == $k)',
			jsonb_build_object('f', tr.function_name, 'k', keys.key))),
	held as (
		select tb.key, ti.instance from tables tb
		join table_instance ti on ti.endpoint_id = tb.endpoint_id and ti.function_name = tb.function_name and ti.ended_at is null
		union
		select a.key, a.instance from unnest($4::text[], $5::text[]) as a(key, instance) join keys on keys.key = a.key),
	counts as (select key, count(*) as n from held group by key),
	incoming as (select instance, min(ord) as ord from unnest($2::text[]) with ordinality u(instance, ord) group by instance),
	fresh as (
		select keys.key, i.instance, i.ord, row_number() over (partition by keys.key order by i.ord) as rn
		from keys cross join incoming i
		where not exists (select 1 from held h where h.key = keys.key and h.instance = i.instance)),
	refused as (
		select f.instance, min(f.ord) as ord, min(f.key) as key from fresh f left join counts c on c.key = f.key
		where coalesce(c.n, 0) + f.rn > $3 group by f.instance)
	select t.component::text, t.endpoint, t.fn,
		coalesce((select tr.refused_digest from table_read tr where tr.endpoint_id = t.endpoint_id and tr.function_name = t.fn), ''),
		coalesce((select array_agg(r.instance order by r.ord) from refused r), '{}'),
		coalesce((select min(r.key) from refused r), ''),
		coalesce((select array_agg(k.key) from keys k), '{}')
	from t`

// tableCap is what the cap made of one group's complete read.
type tableCap struct {
	refused   []string
	before    string // the digest of the rows the table's latest read refused
	component string
	endpoint  string
	table     string
	key       string   // a key the refused rows are past the cap on
	keys      []string // every key the read's poll emits
}

// capTableReads holds each group's complete table read to the per-key
// instance cap (MaxInstancesPerKey) before its rows land: a refused row is
// left out of the read and its samples out of the group, so it is neither an
// instance nor a series, and the group carries the fault naming the cap
// (max_instances) when the refusal differs from the one the table's latest
// read made. The groups are copies; the batch's own are untouched, so a
// retried attempt caps afresh. Reads that refuse nothing pass unchanged.
//
// The count and the admission are one compare-then-act, so before either the
// batch takes the instance-cap lock of every component its complete reads
// land on (lockInstanceCaps): a second batch on one of them, another
// outpost's on the component's other endpoint, waits until the first commits
// and then counts what it admitted (#2902).
func capTableReads(ctx context.Context, q txQuerier, groups []landGroup) ([]landGroup, error) {
	if err := lockInstanceCaps(ctx, q, groups); err != nil {
		return nil, err
	}
	out := groups
	copied := false
	// admitted is what earlier groups of the batch admitted, per component,
	// as parallel key and instance lists.
	type pairs struct{ keys, instances []string }
	admitted := map[string]*pairs{}
	for i, g := range groups {
		if g.TableRead == nil || g.TaskID == "" || len(g.TableRead.Instances) == 0 {
			continue
		}
		var c tableCap
		var comp string
		if err := q.QueryRow(ctx, `select e.component::text from task k join endpoint e on e.id = k.endpoint_id where k.id = $1`, g.TaskID).Scan(&comp); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return nil, fmt.Errorf("storage: land batch: hold the read of task %s to the instance cap: %w", g.TaskID, err)
		}
		earlier := admitted[comp]
		if earlier == nil {
			earlier = &pairs{keys: []string{}, instances: []string{}}
			admitted[comp] = earlier
		}
		if err := q.QueryRow(ctx, instanceCapSQL, g.TaskID, g.TableRead.Instances, MaxInstancesPerKey, earlier.keys, earlier.instances).Scan(
			&c.component, &c.endpoint, &c.table, &c.before, &c.refused, &c.key, &c.keys); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue // a task gone since its group was resolved records no read either
			}
			return nil, fmt.Errorf("storage: land batch: hold the read of task %s to the instance cap: %w", g.TaskID, err)
		}
		if !copied {
			out = slices.Clone(groups)
			copied = true
		}
		out[i] = g.capped(c)
		for _, k := range c.keys {
			for _, in := range out[i].TableRead.Instances {
				earlier.keys, earlier.instances = append(earlier.keys, k), append(earlier.instances, in)
			}
		}
	}
	return out, nil
}

// instanceCapLockPrefix names a component's instance-cap lock:
// `instance-cap/<component id>`, the id (never the name, which an operator
// can change) so one component is always one key.
const instanceCapLockPrefix = "instance-cap/"

// lockInstanceCaps takes, for the rest of the landing's transaction, the
// instance-cap lock of every component the groups' complete reads land on,
// in one statement, sorted by key, so two batches sharing components never
// take them in opposite orders. It is the first lock a landing takes after
// its receipt, before the event rule rows and every lock after them
// (lockGroups), and only a landing takes it, so a batch holding one never
// waits on a lock whose holder waits on it. A read that refuses nothing still
// takes it: whether it refuses is what the count decides. So does an empty
// read, which counts nothing: it is still a complete read of the table, and
// the lock is what serializes two landings of one table, so the one that
// waits records its read after the other's commit (#3114: recordTableReads
// judges every row of a table in one statement, on one snapshot).
func lockInstanceCaps(ctx context.Context, q txQuerier, groups []landGroup) error {
	var tasks []string
	for _, g := range groups {
		if g.TableRead != nil && g.TaskID != "" {
			tasks = append(tasks, g.TaskID)
		}
	}
	if len(tasks) == 0 {
		return nil
	}
	if _, err := q.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended(c.k, 0)) from (
			select distinct $2 || e.component::text as k from task k join endpoint e on e.id = k.endpoint_id
			where k.id = any($1::text[]) and e.component is not null) c
		order by c.k`, tasks, instanceCapLockPrefix); err != nil {
		return fmt.Errorf("storage: land batch: lock the instance caps: %w", err)
	}
	return nil
}

// capped is the group with the refused rows of its read left out, its
// table read counting them, and, when the refusal changed, the fault.
func (g landGroup) capped(c tableCap) landGroup {
	read := &TableReadWrite{Refused: len(c.refused), RefusedDigest: refusedDigest(c.refused)}
	if len(c.refused) == 0 {
		read.Instances = g.TableRead.Instances
		g.TableRead = read
		return g
	}
	refused := make(map[string]bool, len(c.refused))
	for _, in := range c.refused {
		refused[in] = true
	}
	for _, in := range g.TableRead.Instances {
		if !refused[in] {
			read.Instances = append(read.Instances, in)
		}
	}
	g.TableRead = read
	metrics, props, events := len(g.Metrics), len(g.Properties), len(g.Events)
	g.Metrics = slices.DeleteFunc(slices.Clone(g.Metrics), func(m MetricSampleWrite) bool { return refused[m.Instance] })
	g.Properties = slices.DeleteFunc(slices.Clone(g.Properties), func(p PropertySampleWrite) bool { return refused[p.Instance] })
	g.Events = slices.DeleteFunc(slices.Clone(g.Events), func(e EventWrite) bool { return refused[e.Instance] })
	g.capRefused = delivery.Tally{}
	g.capRefused.Add(delivery.Metric, delivery.RefusedInstance, metrics-len(g.Metrics))
	g.capRefused.Add(delivery.Property, delivery.RefusedInstance, props-len(g.Properties))
	g.capRefused.Add(delivery.Event, delivery.RefusedInstance, events-len(g.Events))
	if read.RefusedDigest != c.before {
		g.Events = append(g.Events, EventWrite{OwnerKind: "component", OwnerID: c.component, Key: probekeys.CollectionFailed,
			Instance: c.endpoint, Origin: "caught", Source: c.endpoint, TS: time.Now().UTC(),
			Message: instanceCapFault(c)})
	}
	return g
}

// refusedDigest names a set of refused rows by a digest of their names, in
// read order, empty for none, so a refusal is told once while it lasts.
// Pure.
func refusedDigest(rows []string) string {
	if len(rows) == 0 {
		return ""
	}
	h := sha256.Sum256([]byte(strings.Join(rows, "\x00")))
	return hex.EncodeToString(h[:])
}

// instanceCapFault is the cap's fault: the table, the cap by its name, and
// the rows refused, the first few by name. Pure.
func instanceCapFault(c tableCap) string {
	named := c.refused
	more := ""
	if len(named) > maxInstancesFaultsNamed {
		more = fmt.Sprintf(" and %d more", len(named)-maxInstancesFaultsNamed)
		named = named[:maxInstancesFaultsNamed]
	}
	return fmt.Sprintf("table %q: %d new rows refused (%s%s): the component holds %d instances of %s, the most a key may have, live and missing together (max_instances); the instances it holds keep landing, and a refused row lands once an instance ends",
		c.table, len(c.refused), strings.Join(named, ", "), more, MaxInstancesPerKey, c.key)
}
