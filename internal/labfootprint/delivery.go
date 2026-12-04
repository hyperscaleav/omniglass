package labfootprint

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/closedloop"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// The delivery read (#1641): every telemetry kind's loss across the outpost hop
// (#1692) and the ingest hop over the measured window, reconciled from the
// ledger each batch's receipt carries. A healthy lab reads exactly 0 for
// every kind on every hop. Each lane reads apart (#1696): the outpost lane's
// batches carry their outpost's boot, the push lane's (the API's push route and
// webhooks) the server's own, with no outpost, and cross the ingest hop alone.

// MaxDeliveryWindow is the longest window the read reconciles: receipts are
// pruned at a day, and a window near that would read pruned batches as
// missing.
const MaxDeliveryWindow = 23 * time.Hour

// missingLabel is what a missing item is on the outpost lane: a batch the server Terms whole
// reads under its own cause (#1691) and what the outpost dropped is the outpost
// row's, under its cause, so what is left is an item the outpost shipped that
// never decoded at ingest or was lost between the stream and the store,
// which the read cannot yet tell apart (see the lab guide).
const missingLabel = "shipped by the outpost, never landed: undecodable at ingest, or lost between the stream and the store"

// pushMissingLabel is what a missing item is on the push lane: the server
// mints the ledger as it publishes, a publish the stream refused is taken
// back off it (the pusher was told and still holds its items), and a batch
// the server Terms whole reads under its own cause (#1691), so a hole is a
// batch the stream stored that never decoded at ingest, or one the stream
// gave up before it was read.
const pushMissingLabel = "published by the server, never landed: undecodable at ingest, or dropped by the stream before it was read"

// DeliveryLane is which way a batch came in: from an outpost, or pushed to the
// API.
type DeliveryLane string

// The lanes, in the order the table reads them.
const (
	LaneOutpost DeliveryLane = "outpost"
	LanePush    DeliveryLane = "push"
)

// laneOf is the lane a receipt came in on: a receipt with no outpost is the
// push lane's.
func laneOf(outpost string) DeliveryLane {
	if outpost == "" {
		return LanePush
	}
	return LaneOutpost
}

// DeliveryRead is what the run read for the delivery table: the window, the
// receipts of every boot with a batch minted in it, and whether the
// telemetry stream had settled every batch of theirs when the settle ended.
type DeliveryRead struct {
	// Read is false when the run did not read receipts; Reason says why.
	Read     bool
	Reason   string
	Window   delivery.Window
	Receipts []delivery.Receipt
	// StreamClear is whether the telemetry stream had settled every batch
	// published by Published, the moment every batch the read reconciles
	// was known published (#1758); Backlog is what the server gauged of the
	// stream after the window closed.
	StreamClear bool
	Published   time.Time
	Backlog     Backlog
	// Schedule is the schedule hop's runs due and made per kind (#1693).
	Schedule []ScheduleCount
	// ScheduleByOutpost is the same hop per outpost (#3130).
	ScheduleByOutpost []OutpostSkips
	// OutpostNames is every outpost the lab has; empty when the per-outpost read failed.
	OutpostNames []string
	// Publish is the push lane's turn: the calls that reached it and the
	// calls it refused (#1746).
	Publish PublishCount
}

// DeliveryRow is one kind across one hop of one lane: the same keys for
// every kind, hop and lane, every outcome counted, and loss absent when
// nothing went in. A sim hop row is one protocol instead (#1694), counted in
// requests: the sim cannot know which kinds an answer would have carried.
// The schedule, outpost and sim hops are the outpost lane's alone.
type DeliveryRow struct {
	Lane         DeliveryLane                `json:"lane"`
	Hop          delivery.Hop                `json:"hop"`
	Kind         delivery.Kind               `json:"kind,omitempty"`
	Protocol     string                      `json:"protocol,omitempty"`
	In           uint64                      `json:"in"`
	Out          uint64                      `json:"out"`
	Loss         *float64                    `json:"loss,omitempty"`
	Deduplicated uint64                      `json:"deduplicated"`
	Outcomes     map[delivery.Outcome]uint64 `json:"outcomes"`
}

// Cause is the largest outcome behind the row's loss, empty when nothing was
// lost. It is read from the outcomes, so a row read back from a run's JSON
// names the same cause it did when measured.
func (d DeliveryRow) Cause() delivery.Outcome {
	return delivery.Total{Outcomes: d.Outcomes}.Cause()
}

// Lost is how many items the row lost: in less out.
func (d DeliveryRow) Lost() uint64 {
	if d.Out >= d.In {
		return 0
	}
	return d.In - d.Out
}

// UnsettledBoot is a boot whose batches were not all known when the settle
// ended: no ratio is read from it. A push-lane boot has no outpost.
type UnsettledBoot struct {
	Outpost string `json:"outpost"`
	Boot    string `json:"boot"`
}

// EndedBoot is a boot that cannot settle because its outpost started again
// (#1692), or for the push lane (no outpost) the server did: it is read up to
// Last, its highest seq that landed, and whatever it minted after that went
// with the process, never shipped and uncounted (#1733 counts it). Next is
// the boot that followed and NextMinted its first landed batch.
type EndedBoot struct {
	Outpost    string    `json:"outpost"`
	Boot       string    `json:"boot"`
	Last       uint64    `json:"last_seq"`
	Next       string    `json:"next_boot"`
	NextMinted time.Time `json:"next_minted"`
}

// DeliveryReadOf is the read of one settle poll: the receipts and backlog it
// read, when every batch it reconciles was known published, and whether the
// stream had settled them all by the backlog.
func DeliveryReadOf(w delivery.Window, receipts []delivery.Receipt, backlog Backlog) DeliveryRead {
	published := PublishedAt(w, receipts)
	clear, _ := backlog.Settled(published)
	return DeliveryRead{Read: true, Window: w, Receipts: receipts, StreamClear: clear, Published: published, Backlog: backlog}
}

// PublishedAt is the moment every batch the read reconciles was known
// published, into the telemetry stream or dropped short of it: the latest of
// the mints that proved each boot settled (delivery.Proven), of the first
// mints of the boots that followed an ended one (the old process was gone by
// then, and what it published with it), and the window's close. The mints
// are the outposts' and the server's clocks, read against the server's report
// stamps: one clock in a lab, whose containers share the host's (#1758).
func PublishedAt(w delivery.Window, receipts []delivery.Receipt) time.Time {
	at := w.To
	for _, m := range delivery.Proven(w, receipts) {
		at = laterOf(at, m)
	}
	for _, e := range delivery.EndedOf(delivery.Unsettled(w, receipts), receipts) {
		at = laterOf(at, e.NextMinted)
	}
	return at
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// DeliveryOf reconciles the read into one row per lane and kind the
// window's batches carried across each hop, the outpost lane first and the
// outpost hop then the ingest's in kind order, then the push lane's ingest
// rows in kind order, over the settled boots only. A boot still unsettled is named instead of read;
// while the stream had not settled the batches published, every boot is. With the stream clear,
// an unsettled boot its outpost followed with another boot is ended: it will
// never settle, so it is read as far as it landed and named as ended.
func DeliveryOf(d DeliveryRead) ([]DeliveryRow, []UnsettledBoot, []EndedBoot) {
	unsettled := delivery.Unsettled(d.Window, d.Receipts)
	var ended map[delivery.Boot]delivery.Ended
	if !d.StreamClear {
		unsettled = inWindowBoots(d.Window, d.Receipts)
	} else {
		ended = delivery.EndedOf(unsettled, d.Receipts)
	}
	skip := map[delivery.Boot]bool{}
	var named []UnsettledBoot
	var gone []EndedBoot
	for _, b := range unsettled {
		if e, ok := ended[b]; ok {
			gone = append(gone, EndedBoot{Outpost: b.Outpost, Boot: b.Boot, Last: e.Last, Next: e.Next, NextMinted: e.NextMinted})
			continue
		}
		skip[b] = true
		named = append(named, UnsettledBoot{Outpost: b.Outpost, Boot: b.Boot})
	}
	settled := slices.DeleteFunc(slices.Clone(d.Receipts), func(r delivery.Receipt) bool {
		return skip[delivery.Boot{Outpost: r.Outpost, Boot: r.Boot}]
	})
	var rows []DeliveryRow
	for _, lane := range []DeliveryLane{LaneOutpost, LanePush} {
		mine := slices.DeleteFunc(slices.Clone(settled), func(r delivery.Receipt) bool { return laneOf(r.Outpost) != lane })
		byHop := map[delivery.Hop]map[delivery.Kind]delivery.Total{delivery.Ingest: delivery.Reconcile(d.Window, mine)}
		hops := []delivery.Hop{delivery.Ingest}
		if lane == LaneOutpost {
			// Only an outpost has a spool: the push lane publishes as it mints.
			byHop[delivery.Outpost] = delivery.ReconcileOutpost(d.Window, mine)
			hops = []delivery.Hop{delivery.Outpost, delivery.Ingest}
		}
		for _, k := range delivery.Kinds {
			for _, h := range hops {
				if t, ok := byHop[h][k]; ok {
					rows = append(rows, rowOf(lane, h, k, t))
				}
			}
		}
	}
	return rows, named, gone
}

// rowOf is one kind's total across one hop of one lane as a row: every
// outcome the hop has, counted.
func rowOf(lane DeliveryLane, h delivery.Hop, k delivery.Kind, t delivery.Total) DeliveryRow {
	row := DeliveryRow{Lane: lane, Hop: h, Kind: k, In: t.In, Out: t.Out, Deduplicated: t.Deduplicated,
		Outcomes: map[delivery.Outcome]uint64{}}
	for _, o := range delivery.OutcomesOf(h) {
		row.Outcomes[o] = t.Outcomes[o]
	}
	if l, ok := t.Loss(); ok {
		row.Loss = &l
	}
	return row
}

// SimDeliveryOf is the sim hop (#1694): one row per protocol the outposts
// tallied that the simulated endpoints settled requests on, in protocol
// order, summed over every outpost's closed-loop bracket. In is what the sims
// settled, out what came back to the outpost's tasks; a healthy lab reads 0.
func SimDeliveryOf(brackets []closedloop.OutpostBracket) []DeliveryRow {
	var rows []DeliveryRow
	for _, c := range closedloop.SimHops(brackets) {
		t := delivery.Total{In: uint64(c.In), Out: uint64(c.In - c.Lost), Outcomes: map[delivery.Outcome]uint64{
			delivery.Returned: uint64(c.In - c.Lost), delivery.Withheld: uint64(c.Withheld),
			delivery.Dropped: uint64(c.Dropped), delivery.NotReturned: uint64(c.NotReturned),
		}}
		row := DeliveryRow{Lane: LaneOutpost, Hop: delivery.Sim, Protocol: c.Protocol, In: t.In, Out: t.Out, Outcomes: t.Outcomes}
		if l, ok := t.Loss(); ok {
			row.Loss = &l
		}
		rows = append(rows, row)
	}
	return rows
}

// inWindowBoots is every boot with a batch minted in the window, in outpost and
// boot order.
func inWindowBoots(w delivery.Window, receipts []delivery.Receipt) []delivery.Boot {
	seen := map[delivery.Boot]bool{}
	for _, r := range receipts {
		if r.Boot != "" && r.Seq > 0 && w.Contains(r.Minted) {
			seen[delivery.Boot{Outpost: r.Outpost, Boot: r.Boot}] = true
		}
	}
	return slices.SortedFunc(maps.Keys(seen), func(a, b delivery.Boot) int {
		return strings.Compare(a.Outpost+"\x00"+a.Boot, b.Outpost+"\x00"+b.Boot)
	})
}

// EndToEndOf is each kind's loss over every hop the outpost lane carries it
// across, 1 - prod(1 - loss), for the kinds with a settled ingest row (the last hop; without it
// the kind's delivery is not known) and a ratio on some hop. A hop with
// nothing in has no ratio and loses nothing, so it composes as 0: a schedule
// that skipped every due leaves the ingest nothing to carry, and the kind
// reads the schedule's whole loss. The sim hop's rows are per protocol, not
// per kind, so they compose as one: the requests every protocol lost over the
// requests every protocol settled, read into every kind with a ratio of its
// own. That is a lost reply losing every item it would have carried, in
// proportion to the requests (ADR-1694). The push lane crosses the ingest
// hop alone, so its row is its end to end and it is left out here.
func EndToEndOf(rows []DeliveryRow) map[delivery.Kind]float64 {
	hops := map[delivery.Kind][]float64{}
	ingested := map[delivery.Kind]bool{}
	var simIn, simOut uint64
	for _, r := range rows {
		if r.Lane != LaneOutpost {
			continue
		}
		if r.Hop == delivery.Sim {
			simIn, simOut = simIn+r.In, simOut+r.Out
			continue
		}
		ingested[r.Kind] = ingested[r.Kind] || r.Hop == delivery.Ingest
		if r.Loss != nil {
			hops[r.Kind] = append(hops[r.Kind], *r.Loss)
		}
	}
	if sim, ok := delivery.Loss(simIn, simOut); ok {
		for k := range hops {
			hops[k] = append(hops[k], sim)
		}
	}
	out := map[delivery.Kind]float64{}
	for k, ls := range hops {
		if ingested[k] {
			out[k] = delivery.EndToEnd(ls...)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ReceiptsQuery writes one JSON object a line: every ledgered receipt of
// each boot that minted a batch in (from, to], from that boot's first batch
// in the window on (its batches after the window say whether it has
// settled), and the lower neighbor of that first batch, the boot's highest
// seq below it, which owns the gap below it however long before the window
// it was minted. Beside them, the first landed receipt of every other boot
// of the same outposts minted after from, which says whether a boot that never
// settled was ended by its outpost starting again (#1692).
//
// It costs what its window holds (#1947): the boots come from the minted
// index over the receipts minted after from, each boot's receipts from the
// (boot, seq) index, and the restart probe reads each candidate boot's first
// receipt the same way. A window function over the whole table (#1841's
// answer to a subquery per row) sorted every receipt of the day, which while
// ingest was behind loaded the database the lab was measuring.
func ReceiptsQuery(from, to time.Time) string {
	return fmt.Sprintf(`select row_to_json(r) from (
		with recent as (
			select outpost, boot,
				min(seq) filter (where minted <= to_timestamp(%[2]s)) as first_in
			from telemetry_receipt
			where ledger is not null and boot is not null and minted > to_timestamp(%[1]s)
			group by outpost, boot),
		open_outpost as (select distinct outpost from recent where first_in is not null)
		select t.outpost, t.boot, t.seq, t.minted, t.resolved, t.deliveries, t.ledger, t.outcome, t.outpost_loss
		from recent b cross join lateral (
			select outpost, boot, seq, minted, resolved, deliveries, ledger, outcome, outpost_loss
			from telemetry_receipt where boot = b.boot and ledger is not null and seq >= b.first_in) t
		where b.first_in is not null
		union all
		select n.outpost, n.boot, n.seq, n.minted, n.resolved, n.deliveries, n.ledger, n.outcome, n.outpost_loss
		from recent b cross join lateral (
			select outpost, boot, seq, minted, resolved, deliveries, ledger, outcome, outpost_loss
			from telemetry_receipt where boot = b.boot and ledger is not null and seq < b.first_in
			order by seq desc limit 1) n
		where b.first_in is not null
		union all
		select f.outpost, f.boot, f.seq, f.minted, f.resolved, f.deliveries, f.ledger, f.outcome, f.outpost_loss
		from recent b cross join lateral (
			select outpost, boot, seq, minted, resolved, deliveries, ledger, outcome, outpost_loss
			from telemetry_receipt where boot = b.boot and ledger is not null
			order by seq limit 1) f
		where b.first_in is null and f.minted > to_timestamp(%[1]s)
			and exists (select 1 from open_outpost o where o.outpost is not distinct from b.outpost)
		order by outpost, boot, seq) r`,
		epoch(from), epoch(to))
}

func epoch(t time.Time) string { return strconv.FormatFloat(float64(t.UnixMicro())/1e6, 'f', 6, 64) }

// ParseReceipts reads what ReceiptsQuery writes, the ledger and outcome as
// the receipt packs them (#1699).
func ParseReceipts(out string) ([]delivery.Receipt, error) {
	var rs []delivery.Receipt
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var row struct {
			Outpost     *string              `json:"outpost"`
			Boot        string               `json:"boot"`
			Seq         uint64               `json:"seq"`
			Minted      time.Time            `json:"minted"`
			Resolved    uint64               `json:"resolved"`
			Deliveries  int                  `json:"deliveries"`
			Ledger      []*int64             `json:"ledger"`
			Outcome     []int32              `json:"outcome"`
			OutpostLoss delivery.OutpostLoss `json:"outpost_loss"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, fmt.Errorf("read a receipt %q: %w", line, err)
		}
		declared, err := delivery.DeclaredOf(row.Ledger)
		if err != nil {
			return nil, fmt.Errorf("read a receipt %q: %w", line, err)
		}
		outcome, err := delivery.TallyOf(row.Outcome)
		if err != nil {
			return nil, fmt.Errorf("read a receipt %q: %w", line, err)
		}
		r := delivery.Receipt{Boot: row.Boot, Seq: row.Seq, Minted: row.Minted.UTC(), Resolved: row.Resolved,
			Deliveries: row.Deliveries, Declared: declared, Outcome: outcome, Loss: row.OutpostLoss}
		if row.Outpost != nil {
			r.Outpost = *row.Outpost
		}
		rs = append(rs, r)
	}
	return rs, nil
}

// BacklogSample is one report's read of the telemetry stream as the server
// gauged it: the stream's last sequence (Head) and the consumer's ack floor
// (Floor), each with whether the report carried it, stamped At the report's
// flush, which follows both reads.
type BacklogSample struct {
	At                  time.Time
	Head, Floor         float64
	SeenHead, SeenFloor bool
}

// Backlog is every report the server gauged the telemetry stream in after
// the window closed, oldest first.
type Backlog []BacklogSample

// Settled is whether every batch published by p was answered, landed or
// dropped at the bound, and when not, why (#1758). It needs a head read after
// p: a report's whose previous report flushed at or after p, since a report
// reads before it flushes. Then any report from that one on whose ack floor
// reaches the head proves every batch at or below it answered, however many
// arrived behind it, so a consumer that never empties under steady load
// still settles. A gauge not yet read is unknown, never a settled stream.
// Pure.
func (b Backlog) Settled(p time.Time) (bool, string) {
	first := -1
	for i := 1; i < len(b); i++ {
		if b[i].SeenHead && !b[i-1].At.Before(p) {
			first = i
			break
		}
	}
	if first < 0 {
		return false, "the stream's last sequence was never read after every window batch was known published"
	}
	head := b[first].Head
	floor, seen := 0.0, false
	for _, s := range b[first:] {
		if !s.SeenFloor {
			continue
		}
		if s.Floor >= head {
			return true, ""
		}
		floor, seen = s.Floor, true
	}
	if !seen {
		return false, fmt.Sprintf("the consumer's ack floor was never read after the stream's last sequence %s", count(head))
	}
	return false, fmt.Sprintf("the ack floor reached %s, not yet past the stream's last sequence %s", count(floor), count(head))
}

// LatestFloor is the newest ack floor any report carried, and whether one did.
func (b Backlog) LatestFloor() (float64, bool) {
	for i := len(b) - 1; i >= 0; i-- {
		if b[i].SeenFloor {
			return b[i].Floor, true
		}
	}
	return 0, false
}

// BacklogQuery is every stream head and ack floor gauge the server published
// after a time, oldest first, one `name|epoch|value` a line.
func BacklogQuery(after time.Time) string {
	return fmt.Sprintf(`select mt.name, extract(epoch from m.ts), m.value from metric m
		join metric_series s on s.id = m.series_id join metric_type mt on mt.id = s.metric_type_id
		where mt.name in ('%s', '%s') and m.ts > to_timestamp(%s)
		order by m.ts, mt.name`,
		writerclass.BusStreamLastSeq, writerclass.BusConsumerAckFloor, epoch(after))
}

// ParseBacklog reads what BacklogQuery writes, pairing the two gauges by the
// report that flushed them.
func ParseBacklog(out string) Backlog {
	var b Backlog
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(strings.TrimSpace(line), "|")
		if len(parts) != 3 {
			continue
		}
		ts, err := strconv.ParseFloat(parts[1], 64)
		if err != nil {
			continue
		}
		v, err := strconv.ParseFloat(parts[2], 64)
		if err != nil {
			continue
		}
		at := time.UnixMicro(int64(math.Round(ts * 1e6))).UTC()
		if len(b) == 0 || !b[len(b)-1].At.Equal(at) {
			b = append(b, BacklogSample{At: at})
		}
		s := &b[len(b)-1]
		switch parts[0] {
		case writerclass.BusStreamLastSeq:
			s.Head, s.SeenHead = v, true
		case writerclass.BusConsumerAckFloor:
			s.Floor, s.SeenFloor = v, true
		}
	}
	return b
}

// deliveryTable is the report's delivery section: a row per protocol across
// the sim hop, a row per lane, kind and hop, the outpost lane's end-to-end line,
// then what the sim rows leave out, then each unsettled boot by name with no
// ratio, then what missing means on each lane that read it.
func (r ScaleReport) deliveryTable(b *strings.Builder) {
	if r.DeliveryNotRead != "" && len(r.Delivery) == 0 {
		fmt.Fprintf(b, "%-12s%s\n", "delivery", "not measured: "+r.DeliveryNotRead)
		r.simGap(b)
		return
	}
	// The hop column fits its longest name with two spaces after it, eight
	// wide at least.
	hop := 8
	for _, d := range r.Delivery {
		hop = max(hop, len(d.Hop)+2)
	}
	row := func(cells ...string) {
		fmt.Fprintf(b, "%-12s%-9s%-*s%-9s%-9s%-9s%-7s%s\n", cells[0], cells[1], hop, cells[2], cells[3], cells[4], cells[5], cells[6], cells[7])
	}
	row("delivery", "lane", "hop", "in", "out", "loss", "dedup", "cause")
	missing := map[DeliveryLane]bool{}
	for _, d := range r.Delivery {
		loss, cause := "-", "-"
		if d.Loss != nil {
			loss = ratio(*d.Loss)
		}
		if c := d.Cause(); c != "" {
			cause = string(c)
			missing[d.Lane] = missing[d.Lane] || c == delivery.Missing
		}
		name, dedup := string(d.Kind), strconv.FormatUint(d.Deduplicated, 10)
		switch d.Hop {
		case delivery.Sim:
			// A sim row is a protocol, and the sim hop has no redelivery.
			name, dedup = d.Protocol, "-"
		case delivery.Publish:
			// A publish row counts pushes, and a turn has no redelivery.
			name, dedup = deliverySubject(d), "-"
		}
		row(name, string(d.Lane), string(d.Hop), strconv.FormatUint(d.In, 10), strconv.FormatUint(d.Out, 10), loss, dedup, cause)
	}
	if slices.ContainsFunc(r.Delivery, func(d DeliveryRow) bool { return d.Lane == LaneOutpost }) {
		cells := []string{fmt.Sprintf("%-12s%s", "end to end", LaneOutpost)}
		for _, k := range delivery.Kinds {
			v := "-"
			if l, ok := r.DeliveryEndToEnd[k]; ok {
				v = ratio(l)
			}
			cells = append(cells, string(k)+" "+v)
		}
		b.WriteString(strings.Join(cells, "  ") + "\n")
	}
	if r.DeliveryNotRead != "" {
		fmt.Fprintf(b, "%-12s%s\n", "ingest", "not measured: "+r.DeliveryNotRead)
	}
	r.simGap(b)
	for _, u := range r.DeliveryUnsettled {
		fmt.Fprintf(b, "%-12s%s, boot %s: no ratio\n", "unsettled", bootOwner(u.Outpost), u.Boot)
	}
	for _, e := range r.DeliveryEnded {
		fmt.Fprintf(b, "%-12s%s, boot %s: last seq %d landed, boot %s began %s; anything after %d never shipped, uncounted\n",
			"unshipped", bootOwner(e.Outpost), e.Boot, e.Last, e.Next, e.NextMinted.UTC().Format(time.RFC3339), e.Last)
	}
	if slices.ContainsFunc(r.Delivery, func(d DeliveryRow) bool { return d.Hop == delivery.Publish }) {
		fmt.Fprintf(b, "%-12s%-9s%s\n", "publish", LanePush, publishLabel)
	}
	for _, l := range []struct {
		lane  DeliveryLane
		label string
	}{{LaneOutpost, missingLabel}, {LanePush, pushMissingLabel}} {
		if missing[l.lane] {
			fmt.Fprintf(b, "%-12s%-9s%s\n", "missing", l.lane, l.label)
		}
	}
	if r.DeliveryNote != "" {
		b.WriteString(r.DeliveryNote + "\n")
	}
}

// simGap says what the sim rows leave out: the whole hop when the closed
// loop was not read, or the outposts that restarted in the window or whose sim's
// served fleet changed in it, whose requests no sim row counts (the rows sum
// the other outposts).
func (r ScaleReport) simGap(b *strings.Builder) {
	if r.EndpointsGap != "" {
		fmt.Fprintf(b, "%-12s%s\n", "sim", "not measured: "+r.EndpointsGap)
		return
	}
	if r.Endpoints == nil {
		return
	}
	var restarted []string
	for _, n := range r.Endpoints.Outposts {
		if n.Restarted {
			restarted = append(restarted, n.Outpost)
		}
	}
	if len(restarted) > 0 {
		fmt.Fprintf(b, "%-12snot counted: %s restarted or changed fleet in the window\n", "sim", strings.Join(restarted, ", "))
	}
}

// bootOwner names whose boot a table line is about: its outpost, or the push
// lane, whose boot is the server's own.
func bootOwner(outpost string) string {
	if laneOf(outpost) == LanePush {
		return "push lane"
	}
	return "outpost " + outpost
}

// ratio is a loss for the table: exact 0 as 0, otherwise four significant
// figures.
func ratio(v float64) string { return strconv.FormatFloat(v, 'g', 4, 64) }
