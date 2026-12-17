package capacity

import "math"

// The catalog estimator (#3619): how much evaluation work one system of a
// standard makes each second, worked out from facts an install has: the
// standard's slots and members, the rules that reach it, and how fast the
// values its products report change and fault. It counts two things for each
// rule kind: visits (an owner the pipeline read to decide on, whether it then
// evaluated anything or passed over) and alarm changes (a rule's alarm opening
// or clearing, or a calc output moving). A later slice prices them.
//
// Nothing here knows a standard, a product or a rule by name, and no figure
// here is fitted to counted work. How often a value changes and how often a
// key faults are inputs. An install reads them from its own history. A bench
// reads them from the stream it drives.
//
// Pure: no I/O, no clock.

// The four rule kinds, as the pipeline names them.
const (
	CatalogComponentEvent = "component_event"
	CatalogSystemEvent    = "system_event"
	CatalogComponentCalc  = "component_calc"
	CatalogSystemCalc     = "system_calc"
)

// CatalogKinds are the four rule kinds, in the report's order.
func CatalogKinds() []string {
	return []string{CatalogComponentEvent, CatalogSystemEvent, CatalogComponentCalc, CatalogSystemCalc}
}

// CatalogFault is how a series faults: how many faults begin each second,
// how long one lasts, and how long the series is then held without a healthy
// change (a script's pause; zero for an install). While a series is down or
// held it makes no healthy change.
type CatalogFault struct {
	PerS      float64
	DurationS float64
	QuietS    float64
}

// upShare is the share of time the series is up and free to change.
func (f CatalogFault) upShare() float64 {
	return math.Min(1, math.Max(0, 1-f.PerS*(f.DurationS+f.QuietS)))
}

// CatalogSeries is one key a member reports.
type CatalogSeries struct {
	Key  string
	Lane string
	// SamplesPerS is how often it is sampled; ChangesPerS how often a sample
	// carries a new value while the series is up (healthy changes only).
	SamplesPerS float64
	ChangesPerS float64
	Fault       CatalogFault
	// Together names a movement: series anywhere in the system with the same
	// non-empty label change at the same moments, so a system rule reading
	// them is marked once for the group. Empty is a movement of its own.
	Together string
}

// changeRate is the value changes a second: the healthy ones while up, and
// two for each fault (down, and back).
func (s CatalogSeries) changeRate() float64 {
	return s.ChangesPerS*s.Fault.upShare() + 2*s.Fault.PerS
}

// every is the seconds between samples, 0 when not sampled.
func (s CatalogSeries) every() float64 {
	if s.SamplesPerS <= 0 {
		return 0
	}
	return 1 / s.SamplesPerS
}

// CatalogComponentRule is a component event rule bound to a member, reading
// the member's series of its key.
type CatalogComponentRule struct {
	Key string
	// FireSustainS and ClearSustainS are how long a fire or a clear must hold
	// before it acts.
	FireSustainS, ClearSustainS float64
	// ReadsTime is true when it reads a window, an age or a variable: no
	// sample can be passed over.
	ReadsTime bool
	// Fires is true when a fault of its key fires it.
	Fires bool
	// Effect is the health an alarm of the rule moves its member to
	// ("outage", "degraded"), empty when it moves none.
	Effect string
}

// CatalogCalc is a calc rule: the keys it reads. A component calc rule reads
// them on its member, a system calc rule on every member in a slot.
type CatalogCalc struct {
	Keys []string
	// Window is true when an input is a window or a fold: every sample marks.
	Window bool
	// UnchangedShare is how many of its evaluations leave the output as it
	// was (0 for a continuous reading).
	UnchangedShare float64
}

// CatalogMember is one component of a system: the slot it fills (empty for
// none), what it reports and the rules bound to it.
type CatalogMember struct {
	Slot   string
	Series []CatalogSeries
	Rules  []CatalogComponentRule
	Calc   []CatalogCalc
}

// CatalogSlot is a slot of the standard and the members it needs.
type CatalogSlot struct {
	Name   string
	Quorum int
}

// CatalogRead is a key a system rule reads on the members of a slot.
type CatalogRead struct{ Slot, Key string }

// CatalogSystemRule is a system event rule bound to the standard.
type CatalogSystemRule struct {
	Reads []CatalogRead
	// FireSustainS and ClearSustainS are as a component rule's.
	FireSustainS, ClearSustainS float64
	// Fires and Fault say how often it fires, on each fill: a pick of one
	// member from each slot it reads.
	Fires bool
	Fault CatalogFault
	// Alarm is set for a rule that reads its members' alarms (the platform's
	// own health rules) in place of samples: it fires when an alarm of this
	// effect takes a slot below its quorum, or on a member in no slot.
	Alarm string
}

// CatalogStandard is a standard as its work is estimated from.
type CatalogStandard struct {
	Slots       []CatalogSlot
	Members     []CatalogMember
	SystemRules []CatalogSystemRule
	SystemCalc  []CatalogCalc
}

// CatalogKindWork is one rule kind's work a second.
type CatalogKindWork struct {
	Visits      float64
	Transitions float64
}

// CatalogWork is the work one system makes each second.
type CatalogWork struct {
	// Members is the components in the system's slots.
	Members                                                float64
	ComponentEvent, SystemEvent, ComponentCalc, SystemCalc CatalogKindWork
	// SweepVisits are streaks the sweep acts on when their sustain has run,
	// apart from the passes above.
	SweepVisits float64
}

// Of is the work of one kind, zero for a kind it does not know.
func (w CatalogWork) Of(kind string) CatalogKindWork {
	switch kind {
	case CatalogComponentEvent:
		return w.ComponentEvent
	case CatalogSystemEvent:
		return w.SystemEvent
	case CatalogComponentCalc:
		return w.ComponentCalc
	case CatalogSystemCalc:
		return w.SystemCalc
	}
	return CatalogKindWork{}
}

// CatalogOptions are facts of the build that runs the rules.
type CatalogOptions struct {
	// The seconds between passes. Several marks in one pass are one visit.
	EventPassEveryS, SystemPassEveryS, CalcPassEveryS float64
	// SweepEveryS is the seconds between sweeps, which act on streaks.
	SweepEveryS float64
	// CalcRecheckS is how often a calc rule whose inputs are sampled and
	// never move is computed anyway. A negative value says never.
	CalcRecheckS float64
	// AlarmsMarkSystems is true when a member's alarm that moves its health
	// marks its system (the build that reads alarms in system rules).
	AlarmsMarkSystems bool
}

// CurrentCatalogOptions are the engine's figures today.
func CurrentCatalogOptions() CatalogOptions {
	return CatalogOptions{AlarmsMarkSystems: true}.withDefaults()
}

func (o CatalogOptions) withDefaults() CatalogOptions {
	or := func(v *float64, d float64) {
		if *v == 0 {
			*v = d
		}
	}
	or(&o.EventPassEveryS, 1)
	or(&o.SystemPassEveryS, 1)
	or(&o.CalcPassEveryS, 1)
	or(&o.SweepEveryS, 5)
	or(&o.CalcRecheckS, 7200)
	return o
}

// EstimateCatalogWork is the work one system of s makes each second.
//
//   - A component event rule reads its series once for each value that
//     changes (a property is landed only when it changes; a metric is marked
//     only when it changes), once for each sample of a metric whose rule
//     reads time, and once for each sample of a metric that waits out a
//     sustain.
//   - A system is marked once for a change of a key its rules read on any
//     member, and several marks in a pass are one visit.
//   - A calc rule is marked on an owner when an input moved.
func EstimateCatalogWork(s CatalogStandard, o CatalogOptions) CatalogWork {
	o = o.withDefaults()
	var w CatalogWork
	w.Members = float64(slotted(s.Members))
	alarms := componentEvent(s, o, &w)
	systemEvent(s, o, alarms, &w)
	calcWork(s, o, &w)
	return w
}

func slotted(ms []CatalogMember) int {
	n := 0
	for _, m := range ms {
		if m.Slot != "" {
			n++
		}
	}
	return n
}

func seriesOf(m CatalogMember, key string) (CatalogSeries, bool) {
	for _, s := range m.Series {
		if s.Key == key {
			return s, true
		}
	}
	return CatalogSeries{}, false
}

// fires is whether a fault of the series moves the rule's alarm: it fires
// on a fault, and the fault lasts through the sustain.
func fires(r CatalogComponentRule, f CatalogFault) bool {
	return r.Fires && f.PerS > 0 && f.DurationS >= r.FireSustainS
}

// componentEvent adds the component event rules' work and returns how many
// alarm changes a second move a member's health.
func componentEvent(s CatalogStandard, o CatalogOptions, w *CatalogWork) float64 {
	alarmsPerS := 0.0
	for _, m := range s.Members {
		byKey := map[string][]CatalogComponentRule{}
		var keys []string
		for _, r := range m.Rules {
			if _, ok := seriesOf(m, r.Key); !ok {
				continue
			}
			if _, seen := byKey[r.Key]; !seen {
				keys = append(keys, r.Key)
			}
			byKey[r.Key] = append(byKey[r.Key], r)
		}
		for _, key := range keys {
			ser, _ := seriesOf(m, key)
			rs := byKey[key]
			w.ComponentEvent.Visits += math.Min(seriesMarks(ser, rs, o), 1/o.EventPassEveryS)
			for _, r := range rs {
				if !fires(r, ser.Fault) {
					continue
				}
				w.ComponentEvent.Transitions += 2 * ser.Fault.PerS
				if r.FireSustainS > 0 {
					w.SweepVisits += ser.Fault.PerS
				}
				if r.ClearSustainS > 0 {
					w.SweepVisits += ser.Fault.PerS
				}
				if r.Effect != "" {
					alarmsPerS += 2 * ser.Fault.PerS
				}
			}
		}
	}
	return alarmsPerS
}

// seriesMarks is how often a series is marked for a read each second.
func seriesMarks(ser CatalogSeries, rs []CatalogComponentRule, o CatalogOptions) float64 {
	reads := false
	for _, r := range rs {
		reads = reads || r.ReadsTime
	}
	rate := ser.changeRate()
	if ser.Lane == LaneMetric && reads {
		return math.Max(ser.SamplesPerS, rate)
	}
	if ser.Lane != LaneMetric {
		return rate
	}
	// A metric that waits out a sustain is marked on each sample until the
	// streak acts: the sustain, and on average half a sweep, long.
	var fire, clr float64
	for _, r := range rs {
		if fires(r, ser.Fault) {
			fire = math.Max(fire, r.FireSustainS)
			clr = math.Max(clr, r.ClearSustainS)
		}
	}
	wait := 0.0
	if fire > 0 {
		wait += fire + o.SweepEveryS/2
	}
	if clr > 0 {
		wait += clr + o.SweepEveryS/2
	}
	return rate + ser.Fault.PerS*wait*ser.SamplesPerS
}

// systemEvent adds the system event rules' work. Each source of marks is the
// chance it marks the system in one pass; they are independent.
func systemEvent(s CatalogStandard, o CatalogOptions, alarmsPerS float64, w *CatalogWork) {
	if len(s.SystemRules) == 0 {
		return
	}
	tick := o.SystemPassEveryS
	sources := readSources(s, tick)
	if o.AlarmsMarkSystems && alarmsPerS > 0 {
		sources = append(sources, math.Min(1, alarmsPerS*tick))
	}
	dueRate := 0.0
	for _, r := range s.SystemRules {
		if r.Alarm != "" {
			w.SystemEvent.Transitions += 2 * alarmEpisodes(s, r)
			continue
		}
		n := fills(s, r)
		if n == 0 || !r.Fires || r.Fault.PerS <= 0 || r.Fault.DurationS < r.FireSustainS {
			continue
		}
		w.SystemEvent.Transitions += float64(n) * 2 * r.Fault.PerS
		if r.FireSustainS > 0 {
			dueRate += float64(n) * r.Fault.PerS
		}
		if r.ClearSustainS > 0 {
			dueRate += float64(n) * r.Fault.PerS
		}
	}
	if dueRate > 0 {
		sources = append(sources, math.Min(1, dueRate*tick))
	}
	w.SystemEvent.Visits = markedShare(sources) / tick
}

// markedShare is the chance at least one of independent sources marks.
func markedShare(ps []float64) float64 {
	none := 1.0
	for _, p := range ps {
		none *= 1 - p
	}
	return 1 - none
}

// readSources are the sources that mark a system by a change of a key its
// rules read: each member's poll (its keys move on their own), and each
// movement the series share (labelled Together).
func readSources(s CatalogStandard, tick float64) []float64 {
	type read struct {
		m   int
		key string
	}
	seen := map[read]bool{}
	type entry struct {
		ser CatalogSeries
		m   int
	}
	var entries []entry
	for _, r := range s.SystemRules {
		for _, rd := range r.Reads {
			for i, m := range s.Members {
				if m.Slot != rd.Slot || seen[read{i, rd.Key}] {
					continue
				}
				ser, ok := seriesOf(m, rd.Key)
				if !ok {
					continue
				}
				seen[read{i, rd.Key}] = true
				entries = append(entries, entry{ser, i})
			}
		}
	}
	// A key marks per change (a property) or per sample (a metric).
	rate := func(e CatalogSeries) float64 {
		if e.Lane == LaneMetric && e.SamplesPerS > 0 {
			return e.SamplesPerS
		}
		return e.changeRate()
	}
	labelled := map[string]bool{}
	type pollKey struct {
		m     int
		every float64
	}
	byPoll := map[pollKey][]float64{}
	var order []pollKey
	var out []float64
	for _, e := range entries {
		if e.ser.Together != "" {
			if labelled[e.ser.Together] {
				continue
			}
			labelled[e.ser.Together] = true
			out = append(out, groupPolls([]float64{rate(e.ser)}, e.ser.every())*tick)
			continue
		}
		pk := pollKey{e.m, e.ser.every()}
		if _, ok := byPoll[pk]; !ok {
			order = append(order, pk)
		}
		byPoll[pk] = append(byPoll[pk], rate(e.ser))
	}
	for _, pk := range order {
		out = append(out, groupPolls(byPoll[pk], pk.every)*tick)
	}
	for i := range out {
		out[i] = math.Min(1, out[i])
	}
	return out
}

// groupPolls is the marks a second of keys landed together every `every`
// seconds, each moving on its own: a poll marks when any key moved. With no
// poll interval each key marks by itself.
func groupPolls(rates []float64, every float64) float64 {
	if every <= 0 {
		sum := 0.0
		for _, r := range rates {
			sum += r
		}
		return sum
	}
	still := 1.0
	for _, r := range rates {
		still *= 1 - math.Min(1, r*every)
	}
	return (1 - still) / every
}

// fills is how many picks of one member from each slot a rule reads: none
// when a slot it reads has no member.
func fills(s CatalogStandard, r CatalogSystemRule) int {
	if len(r.Reads) == 0 {
		return 0
	}
	n := 1
	seen := map[string]bool{}
	for _, rd := range r.Reads {
		if seen[rd.Slot] {
			continue
		}
		seen[rd.Slot] = true
		n *= membersIn(s, rd.Slot)
	}
	return n
}

func membersIn(s CatalogStandard, slot string) int {
	n := 0
	for _, m := range s.Members {
		if m.Slot == slot {
			n++
		}
	}
	return n
}

func quorumOf(s CatalogStandard, slot string) int {
	for _, sl := range s.Slots {
		if sl.Name == slot {
			return sl.Quorum
		}
	}
	return 1
}

// alarmEpisodes is how many times a second a platform rule opens on the
// system. A member's alarm of the effect the rule reads holds it while the
// alarm takes the member's slot below its quorum (a member in no slot always
// counts). The rule holds one alarm on the system, so an alarm opens it only
// when no other one holds it; alarms are taken as independent.
func alarmEpisodes(s CatalogStandard, r CatalogSystemRule) float64 {
	var perS, open []float64
	for _, m := range s.Members {
		if m.Slot != "" && membersIn(s, m.Slot)-1 >= quorumOf(s, m.Slot) {
			continue
		}
		for _, cr := range m.Rules {
			ser, ok := seriesOf(m, cr.Key)
			if !ok || cr.Effect != r.Alarm || !fires(cr, ser.Fault) || ser.Fault.DurationS < r.FireSustainS {
				continue
			}
			perS = append(perS, ser.Fault.PerS)
			open = append(open, math.Min(1, ser.Fault.PerS*(ser.Fault.DurationS-cr.FireSustainS+cr.ClearSustainS)))
		}
	}
	total := 0.0
	for i, rate := range perS {
		for j, share := range open {
			if j != i {
				rate *= 1 - share
			}
		}
		total += rate
	}
	return total
}

func calcWork(s CatalogStandard, o CatalogOptions, w *CatalogWork) {
	tick := o.CalcPassEveryS
	for _, c := range s.SystemCalc {
		var inputs []CatalogSeries
		for _, m := range s.Members {
			if m.Slot == "" {
				continue
			}
			inputs = append(inputs, readsOf(m, c)...)
		}
		visits, moved := calcVisits(inputs, c, o, tick)
		w.SystemCalc.Visits += visits
		w.SystemCalc.Transitions += moved * (1 - c.UnchangedShare)
	}
	for _, m := range s.Members {
		for _, c := range m.Calc {
			visits, moved := calcVisits(readsOf(m, c), c, o, tick)
			w.ComponentCalc.Visits += visits
			w.ComponentCalc.Transitions += moved * (1 - c.UnchangedShare)
		}
	}
}

// readsOf is the series of m that a calc rule reads.
func readsOf(m CatalogMember, c CatalogCalc) []CatalogSeries {
	var out []CatalogSeries
	for _, k := range c.Keys {
		if ser, ok := seriesOf(m, k); ok {
			out = append(out, ser)
		}
	}
	return out
}

// calcVisits is the marks a second one calc rule gets on one owner, and the
// share of them an input moved (the rest are the recheck): each input marks
// on a change, or on each sample when it is windowed, and marks in one pass
// are one.
func calcVisits(inputs []CatalogSeries, c CatalogCalc, o CatalogOptions, tick float64) (visits, moved float64) {
	if len(inputs) == 0 {
		return 0, 0
	}
	var ps []float64
	for _, in := range inputs {
		r := in.changeRate()
		if c.Window {
			r = math.Max(in.SamplesPerS, r)
		}
		ps = append(ps, math.Min(1, r*tick))
	}
	moved = markedShare(ps) / tick
	if o.CalcRecheckS > 0 {
		ps = append(ps, math.Min(1, tick/o.CalcRecheckS))
	}
	return markedShare(ps) / tick, moved
}
