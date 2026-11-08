package spikes

import "math"

// Detector index.
const (
	Naive = 0
	Early = 1
)

var detNames = [2]string{"naive", "early"}

// Alert is one alarm of one detector, classified against the ground truth
// that only the simulation knows.
type Alert struct {
	ID, Det, Topic, T int
	True              bool
	Cause             string // res | planned | dup | noise
}

// ResTruth is a resonance as the simulation knows it.
type ResTruth struct {
	Topic, On, End int
	Delay          [2]int // minutes from onset to the detector's alarm, -1 none yet
	Busy           int    // bit 1 naive, bit 2 early: already in an alert episode at onset
	Resolved       bool
}

type dupTruth struct{ Topic, T int }

// Metrics of one detector over the counted period.
type Metrics struct {
	Alerts int     `json:"alerts"`
	FA     int     `json:"fa"`     // false alarms
	TP     int     `json:"tp"`     // alarms during a resonance
	Caught int     `json:"caught"` // resolved resonances with an alarm
	Missed int     `json:"missed"` // resolved resonances without one
	Last   int     `json:"last"`   // delay on the latest resolved resonance; -1 none, -2 missed
	Avg    float64 `json:"avg"`    // mean delay over caught resonances
	Dups   int     `json:"dups"`   // naive: duplicates counted; early: duplicates dropped
	sumDel int
}

// Lead compares the detectors on resolved resonances.
type Lead struct {
	N         int     `json:"n"`    // both caught
	Avg       float64 `json:"avg"`  // mean (naive - early) delay, minutes
	Last      int     `json:"last"` // on the latest resolved resonance (valid if HasLast)
	HasLast   bool    `json:"hasLast"`
	Ahead     int     `json:"ahead"`     // early strictly earlier
	EarlyOnly int     `json:"earlyOnly"` // naive missed it
	NaiveOnly int     `json:"naiveOnly"` // early missed it
	sum       int
}

// World is one stream with both detectors. In live mode the generator feeds
// it minute by minute; in replay mode a recorded list of deliveries does.
type World struct {
	prof   int
	budget float64

	gen  *Gen
	data []Event // replay: deliveries sorted by arrival
	di   int

	c   Counter
	tp  [NTopics]topicState
	now int // last processed minute
	t0  int // first minute that counts (alerts, metrics)

	allowed    [NTopics]int
	calN, calE [NTopics]int
	calRows    [NTopics][]calRow
	calibrated bool

	res     []ResTruth
	planned []Planned
	dups    []dupTruth
	inject  []Event // redelivered messages, delivered on the next tick
	recent  [NTopics][]Event

	alerts []Alert
	m      [2]Metrics
	lead   Lead
	evs    []Ev

	// replay only
	from, to int
	finals   [NTopics][]int32 // final capped counts per minute of the recording

	trace func(t, topic int, b *bin, S float64, open bool) // tests
}

func newWorld(prof int, budget float64) *World {
	w := &World{prof: prof, budget: budget, now: -1}
	w.m[Naive].Last, w.m[Early].Last = -1, -1
	w.allowed = apportion(int(math.Round(budget*CalibDays)), Profiles[prof].W)
	for i := range w.calRows {
		w.calRows[i] = make([]calRow, 0, CalibTo-CalibFrom)
	}
	return w
}

// NewLive builds the live world: three weeks of history (the first week warms
// the baseline, the next two fit both thresholds), then runs on to LiveStart.
func NewLive(seed uint64, prof int, budget float64) *World {
	w := newWorld(prof, budget)
	w.gen = NewGen(seed, Profiles[prof])
	w.t0 = LiveStart
	w.RunTo(LiveStart - 1)
	return w
}

// Scenario of the backtest: resonances at fixed moments of the recording.
var btSchedule = []struct{ Topic, At int }{
	{2, BTFrom + 3*60 + 10},             // Fri 03:10, app outage at night
	{0, BTFrom + 13*60 + 30},            // Fri 13:30, prices, daytime peak
	{4, BTFrom + DayMin + 10*60 + 40},   // Sat 10:40, scam wave on a weekend
	{1, BTFrom + 2*DayMin + 19*60 + 20}, // Sun 19:20, service, evening
}

var btPress = []struct{ Topic, At int }{
	{3, BTFrom + 11*60},          // Fri 11:00
	{0, BTFrom + DayMin + 12*60}, // Sat 12:00
}

// BTSeed is the fixed seed of the recorded history.
const BTSeed = 2026

// NewBacktest records three days of the stream (with the scheduled events)
// and replays them through the detectors with a virtual clock. cut >= 0
// drops every delivery that arrived after minute cut (tests: "the future is
// deleted").
func NewBacktest(seed uint64, prof int, budget float64, cut int) *World {
	w := newWorld(prof, budget)
	g := NewGen(seed, Profiles[prof])
	w.gen = g
	w.t0 = BTFrom
	w.from, w.to = BTFrom, BTTo
	w.RunTo(BTFrom - 1)

	// record: the generator runs ahead; the detectors will only see each
	// delivery when the virtual clock reaches its arrival minute
	for t := BTFrom; t < BTTo; t++ {
		for _, s := range btSchedule {
			if s.At == t {
				r := g.StartRes(s.Topic, t)
				w.res = append(w.res, ResTruth{Topic: s.Topic, On: t, End: r.End(), Delay: [2]int{-1, -1}})
			}
		}
		for _, p := range btPress {
			if p.At == t {
				g.pressRelease(g.ex, p.Topic, t, false)
			}
		}
		for _, e := range g.Minute(t) {
			if cut < 0 || int(e.A) <= cut {
				w.data = append(w.data, e)
			}
		}
	}
	w.planned = append(w.planned, g.TakePlanned()...)
	w.gen = nil

	// final counts, as a detector would know them after everything arrived
	c := w.c
	for i := range w.finals {
		w.finals[i] = make([]int32, BTTo-BTFrom)
	}
	for _, e := range w.data {
		if r := c.ingest(e); r.counts && int(e.T) >= BTFrom {
			w.finals[e.Topic][int(e.T)-BTFrom]++
		}
	}
	return w
}

// Now is the last processed minute.
func (w *World) Now() int { return w.now }

// Done reports whether a replay reached its end.
func (w *World) Done() bool { return w.gen == nil && w.now >= w.to-1 }

// RunTo processes minutes up to and including t.
func (w *World) RunTo(t int) {
	for w.now < t && !w.Done() {
		w.Tick()
	}
}

// Run advances n minutes.
func (w *World) Run(n int) {
	for i := 0; i < n && !w.Done(); i++ {
		w.Tick()
	}
}

// Tick processes the next minute: deliver what arrives in it, then evaluate
// every topic. The detectors only ever see deliveries with arrival <= t.
func (w *World) Tick() {
	t := w.now + 1
	w.now = t
	for i := range w.tp {
		w.tp[i].open(t)
	}
	for k := range w.res {
		if r := &w.res[k]; r.On == t {
			ts := &w.tp[r.Topic]
			if ts.nOpen {
				r.Busy |= 1
			}
			if ts.eOpen {
				r.Busy |= 2
			}
		}
	}
	var in []Event
	if w.gen != nil {
		in = w.gen.Minute(t)
		w.planned = append(w.planned, w.gen.TakePlanned()...)
	} else {
		j := w.di
		for j < len(w.data) && int(w.data[j].A) <= t {
			j++
		}
		in = w.data[w.di:j]
		w.di = j
	}
	for _, e := range in {
		w.deliver(t, e, false)
	}
	if len(w.inject) > 0 {
		for _, e := range w.inject {
			w.deliver(t, e, true)
		}
		w.inject = w.inject[:0]
	}
	for i := range w.tp {
		w.evaluate(t, i)
	}
	if t == CalibTo-1 && !w.calibrated {
		w.calibrate()
	}
	w.resolve(t)
	if t%10 == 0 {
		w.pruneRecent()
	}
}

func (w *World) deliver(t int, e Event, redelivered bool) {
	ts := &w.tp[e.Topic]
	ts.bin(t).r++
	r := w.c.ingest(e)
	if r.dup {
		if t >= w.t0 {
			w.m[Naive].Dups++
			w.m[Early].Dups++
		}
		return
	}
	if !redelivered && t >= w.t0-25 && w.gen != nil {
		w.recent[e.Topic] = append(w.recent[e.Topic], e)
	}
	if b := ts.bin(int(e.T)); b != nil {
		if r.counts {
			b.x++
		}
		if r.first {
			b.u++
		}
	}
	if r.flagged && t >= w.t0 {
		w.emit(Ev{K: "capped", T: t, Tp: int(e.Topic), N: flagCopies})
	}
}

func (w *World) evaluate(t, i int) {
	ts := &w.tp[i]
	b := ts.bin(t)
	b.x0 = b.x
	inc, elev := ts.earlyStep(t, b)
	r5 := int(ts.sum(t, 5, fr))

	if !w.calibrated {
		if t >= CalibFrom && t < CalibTo {
			w.calRows[i] = append(w.calRows[i], calRow{inc: float32(inc), elev: elev, r5: int32(r5)})
		}
		return
	}
	if earlyAlarm(&ts.S, &ts.eOpen, &ts.eQuiet, ts.h, inc, elev) {
		w.alarm(Early, i, t)
	}
	if naiveAlarm(&ts.nOpen, &ts.nQuiet, ts.H, r5) {
		w.alarm(Naive, i, t)
	}
	b.s = float32(math.Min(2, ts.S/ts.h))
	if w.trace != nil {
		w.trace(t, i, b, ts.S, ts.eOpen)
	}
}

// calibrate fits both detectors on the same history to the same total
// allowance of alarms (budget x 14 days). The naive threshold is a message
// count, so each topic gets its own H and its weight's share of the
// allowance; the early statistic is unit-free, so one threshold (scaled by
// weight) covers all topics. There are no resonances in the history: every
// alarm there is a false one.
func (w *World) calibrate() {
	total := 0
	for _, a := range w.allowed {
		total += a
	}
	scale := weightScale(Profiles[w.prof].W)
	h := fitEarly(w.calRows, scale, total)
	var H [NTopics]int
	for i := range w.tp {
		ts := &w.tp[i]
		ts.h = h * scale[i]
		w.calE[i] = countEarly(w.calRows[i], ts.h)
		H[i], w.calN[i] = fitNaive(w.calRows[i], w.allowed[i])
	}
	H, w.calN = topUpNaive(w.calRows, H, w.calN, total)
	for i := range w.tp {
		w.tp[i].H = H[i]
		w.calRows[i] = nil
	}
	w.calibrated = true
}

func (w *World) alarm(det, topic, t int) {
	if t < w.t0 {
		return
	}
	a := Alert{ID: len(w.alerts) + 1, Det: det, Topic: topic, T: t, Cause: "noise"}
	for k := range w.res {
		r := &w.res[k]
		if r.Topic == topic && t >= r.On && t <= r.End+Grace {
			a.True, a.Cause = true, "res"
			if r.Delay[det] < 0 {
				r.Delay[det] = t - r.On
			}
			break
		}
	}
	if !a.True {
		for _, d := range w.dups {
			if d.Topic == topic && t-d.T >= 0 && t-d.T <= 6 {
				a.Cause = "dup"
			}
		}
		for _, p := range w.planned {
			if p.Topic == topic && t-p.T >= 0 && t-p.T <= 60 {
				a.Cause = "planned"
			}
		}
	}
	w.alerts = append(w.alerts, a)
	m := &w.m[det]
	m.Alerts++
	if a.True {
		m.TP++
	} else {
		m.FA++
	}

	ts := &w.tp[topic]
	ev := Ev{K: "alert", T: t, Tp: topic, ID: a.ID, D: detNames[det], C: a.Cause}
	if a.True {
		ev.Tr = 1
	}
	if det == Naive {
		ev.N = int(ts.sum(t, 5, fr))
		ev.H = float64(ts.H)
	} else {
		x15, m15 := ts.sum(t, 15, fx0), ts.sum(t, 15, fmu)
		if m15 > 0 {
			ev.Pct = int(math.Round((x15/m15 - 1) * 100))
		}
		ev.Slot = (t - t%slotMin) % WeekMin // "usual for Tuesday 14:00": the half-hour of the week
		ev.Src = int(ts.sum(t, 15, fu))
		ev.N = int(x15)
		ev.Acc = accel(ts, t)
	}
	w.emit(ev)
}

// accel counts consecutive 5-minute windows (newest first) that each grew.
func accel(ts *topicState, t int) int {
	n := 0
	prev := ts.sum(t, 5, fx0)
	for k := 1; k <= 4; k++ {
		cur := ts.sum(t-5*k, 5, fx0)
		if prev <= cur {
			break
		}
		n++
		prev = cur
	}
	return n
}

// resolve closes resonances whose grace period ended.
func (w *World) resolve(t int) {
	for k := range w.res {
		r := &w.res[k]
		// a replay that reached its end resolves what is left
		if r.Resolved || (t < r.End+Grace && !(w.gen == nil && t >= w.to-1)) {
			continue
		}
		r.Resolved = true
		for d := 0; d < 2; d++ {
			m := &w.m[d]
			if r.Delay[d] >= 0 {
				m.Caught++
				m.sumDel += r.Delay[d]
				m.Avg = float64(m.sumDel) / float64(m.Caught)
				m.Last = r.Delay[d]
			} else {
				m.Missed++
				m.Last = -2
			}
		}
		e, n := r.Delay[Early], r.Delay[Naive]
		L := &w.lead
		switch {
		case e >= 0 && n >= 0:
			L.N++
			L.sum += n - e
			L.Avg = float64(L.sum) / float64(L.N)
			L.Last, L.HasLast = n-e, true
			if n > e {
				L.Ahead++
			}
		case e >= 0:
			L.EarlyOnly++
			L.HasLast = false
		case n >= 0:
			L.NaiveOnly++
			L.HasLast = false
		default:
			L.HasLast = false
		}
		w.emit(Ev{K: "res_end", T: t, Tp: r.Topic, E: delayOr(e), NN: delayOr(n), B: r.Busy})
	}
}

// delayOr maps "no alarm" (-1) to the -2 the page reads as "missed" and keeps
// 0 distinguishable from an omitted field (alarms come at least a minute in).
func delayOr(d int) int {
	if d < 0 {
		return -2
	}
	return d
}

func (w *World) emit(e Ev) {
	if len(w.evs) < 400 {
		w.evs = append(w.evs, e)
	}
}

// ── user actions (live) ──────────────────────────────────────────────────

// StartRes launches a resonance in topic from the next minute. It returns
// false if one is already running there.
func (w *World) StartRes(topic int) bool {
	if w.gen == nil || w.ActiveRes(topic) {
		return false
	}
	on := w.now + 1
	s := w.gen.StartRes(topic, on)
	w.res = append(w.res, ResTruth{Topic: topic, On: on, End: s.End(), Delay: [2]int{-1, -1}})
	w.emit(Ev{K: "res_start", T: on, Tp: topic})
	return true
}

// ActiveRes reports whether topic has an unresolved resonance.
func (w *World) ActiveRes(topic int) bool {
	for _, r := range w.res {
		if r.Topic == topic && !r.Resolved {
			return true
		}
	}
	return false
}

// PressRelease publishes a press release in topic next minute.
func (w *World) PressRelease(topic int) bool {
	if w.gen == nil {
		return false
	}
	w.gen.PressRelease(topic, w.now+1)
	w.emit(Ev{K: "planned", T: w.now + 1, Tp: topic})
	return true
}

// Redeliver sends the last 20 minutes of topic's messages again (a consumer
// restarted and the broker replays from an old offset). Same ids.
func (w *World) Redeliver(topic int) int {
	if w.gen == nil {
		return 0
	}
	keep := w.recent[topic][:0]
	for _, e := range w.recent[topic] {
		if int(e.A) > w.now-20 {
			keep = append(keep, e)
		}
	}
	w.recent[topic] = keep
	w.inject = append(w.inject, keep...)
	w.dups = append(w.dups, dupTruth{Topic: topic, T: w.now + 1})
	w.emit(Ev{K: "dup", T: w.now + 1, Tp: topic, N: len(keep)})
	return len(keep)
}

// pruneRecent keeps the redelivery buffers short.
func (w *World) pruneRecent() {
	for i := range w.recent {
		r := w.recent[i]
		j := 0
		for j < len(r) && int(r[j].A) <= w.now-25 {
			j++
		}
		if j > 0 {
			w.recent[i] = append(r[:0], r[j:]...)
		}
	}
}

// Alerts returns all counted alarms (tests).
func (w *World) Alerts() []Alert { return w.alerts }

// Res returns the ground-truth resonances (tests).
func (w *World) Res() []ResTruth { return w.res }

// M returns the metrics of one detector.
func (w *World) M(det int) Metrics { return w.m[det] }

// LeadStats returns the comparison on resolved resonances.
func (w *World) LeadStats() Lead { return w.lead }

// Calib returns per-topic allowance and history alarm counts (naive, early).
func (w *World) Calib() (allowed, naive, early [NTopics]int) { return w.allowed, w.calN, w.calE }

// Thresholds of topic i.
func (w *World) Thresholds(i int) (H int, h float64) { return w.tp[i].H, w.tp[i].h }
