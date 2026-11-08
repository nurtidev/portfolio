package spikes

import "math"

// ── ingestion: dedup by message id, reprint cap by publication ──────────────

// flagCopies: a publication with this many copies is reported in the feed
// (press releases always get there, ordinary stories practically never).
const flagCopies = 20

const (
	dedupBits  = 1 << 20 // window of recent message ids (~days of traffic)
	dedupWords = dedupBits / 64
	storyN     = 8192 // recent publications per topic
	ringN      = 512  // minutes of per-topic history (chart window + late records)
)

type storySlot struct {
	id      uint32
	n       uint16 // messages of this publication seen (deduplicated)
	flagged bool   // "copies ignored" already reported
}

// Counter is the part of the early detector that turns raw deliveries into
// counts: every message id once, every publication at most Cap times. It is
// a value type (fixed arrays only) so the backtest can copy it.
type Counter struct {
	seen  [dedupWords]uint64
	maxID uint64
	st    [NTopics][storyN]storySlot
}

// seenBefore marks id as seen and reports whether it already was. Ids are
// assigned in increasing order, late records come with older ids; anything
// older than the window counts as a duplicate.
func (c *Counter) seenBefore(id uint64) bool {
	if id > c.maxID {
		if id-c.maxID >= dedupBits {
			c.seen = [dedupWords]uint64{}
		} else {
			for j := c.maxID + 1; j <= id; j++ {
				c.seen[(j%dedupBits)/64] &^= 1 << (j % 64)
			}
		}
		c.maxID = id
	} else if c.maxID-id >= dedupBits {
		return true
	}
	w, b := (id%dedupBits)/64, uint64(1)<<(id%64)
	if c.seen[w]&b != 0 {
		return true
	}
	c.seen[w] |= b
	return false
}

// ingestResult tells the caller how one delivery counts.
type ingestResult struct {
	dup     bool // already seen: ignored entirely by the early detector
	counts  bool // counts toward the capped mention count
	first   bool // first message of a new publication
	flagged bool // this publication just reached flagCopies copies
}

func (c *Counter) ingest(e Event) ingestResult {
	if c.seenBefore(e.ID) {
		return ingestResult{dup: true}
	}
	s := &c.st[e.Topic][e.Story%storyN]
	switch {
	case s.id == e.Story:
	case e.Story > s.id:
		*s = storySlot{id: e.Story}
	default: // a publication older than the ring: treat it as already capped
		return ingestResult{}
	}
	if s.n < math.MaxUint16 {
		s.n++
	}
	r := ingestResult{counts: s.n <= Cap, first: s.n == 1}
	if !s.flagged && int(s.n) >= flagCopies {
		s.flagged = true
		r.flagged = true
	}
	return r
}

// ── per-topic state ──────────────────────────────────────────────────────

// bin is one minute of one topic.
type bin struct {
	t   int32   // minute this slot holds
	x   int32   // capped mentions published in this minute, as known now
	x0  int32   // x at the moment the minute was evaluated (what the decision saw)
	r   int32   // raw deliveries that arrived in this minute (duplicates included)
	u   int32   // new publications whose first message is from this minute
	mu  float32 // early: expected x0 for this minute
	vr  float32 // early: variance of x0 (phi*mu)
	s   float32 // early: CUSUM / threshold after this minute
	inc float32 // early: CUSUM increment of this minute
}

const (
	slotMin   = 30 // baseline resolution: half an hour
	slotsDay  = DayMin / slotMin
	baseCount = 180 // a slot averages ~6 days of its minutes, then forgets slowly
)

// dayType: weekdays share a profile, Saturday and Sunday have their own.
func dayType(day int) int {
	switch day % 7 {
	case 5:
		return 1
	case 6:
		return 2
	}
	return 0
}

type baseline struct {
	v  [3][slotsDay]float64
	c  [3][slotsDay]float64 // effective sample count
	gm float64              // overall running mean, fallback for empty slots
}

func (b *baseline) val(k int) float64 {
	if k < 0 {
		return b.gm
	}
	day, s := k/slotsDay, k%slotsDay
	dt := dayType(day)
	if b.c[dt][s] > 0 {
		return b.v[dt][s]
	}
	if dt != 0 && b.c[0][s] > 0 {
		return b.v[0][s] * 0.6
	}
	return b.gm
}

// at interpolates between the centres of the two nearest half-hour slots.
func (b *baseline) at(t int) (k int, f, mu float64) {
	m := t - slotMin/2
	k = floorDiv(m, slotMin)
	f = float64(m-k*slotMin) / slotMin
	return k, f, (1-f)*b.val(k) + f*b.val(k+1)
}

func (b *baseline) learn(k int, f, x float64) {
	b.gm += (x - b.gm) * 0.002
	for j, w := range [2]float64{1 - f, f} {
		if w <= 0 {
			continue
		}
		kk := k + j
		if kk < 0 {
			continue
		}
		dt, s := dayType(kk/slotsDay), kk%slotsDay
		c := &b.c[dt][s]
		*c += w
		n := math.Min(*c, baseCount)
		b.v[dt][s] += w / n * (x - b.v[dt][s])
	}
}

func floorDiv(a, b int) int {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

type topicState struct {
	ring [ringN]bin

	// early
	base   baseline
	phi    float64
	lvl    float64 // today vs usual
	S, h   float64
	eOpen  bool
	eQuiet int

	// naive
	H      int
	nOpen  bool
	nQuiet int
}

func (ts *topicState) bin(t int) *bin {
	b := &ts.ring[t&(ringN-1)]
	if int(b.t) != t {
		return nil
	}
	return b
}

func (ts *topicState) open(t int) *bin {
	b := &ts.ring[t&(ringN-1)]
	*b = bin{t: int32(t)}
	return b
}

// sum over minutes (t-n, t] of a bin field.
func (ts *topicState) sum(t, n int, f func(*bin) float64) float64 {
	s := 0.0
	for k := t - n + 1; k <= t; k++ {
		if b := ts.bin(k); b != nil {
			s += f(b)
		}
	}
	return s
}

func fx0(b *bin) float64 { return float64(b.x0) }
func fx(b *bin) float64  { return float64(b.x) }
func fr(b *bin) float64  { return float64(b.r) }
func fu(b *bin) float64  { return float64(b.u) }
func fmu(b *bin) float64 { return float64(b.mu) }
func fvr(b *bin) float64 { return float64(b.vr) }

// earlyStep evaluates minute t for the early detector: the CUSUM increment
// from the frozen count x0, then the baseline learns from a winsorized x0.
// It returns the increment and whether the topic is "elevated" (keeps an
// open alert episode open).
func (ts *topicState) earlyStep(t int, b *bin) (inc float64, elevated bool) {
	if ts.phi == 0 {
		ts.phi, ts.lvl = 1.5, 1
	}
	k, f, usual := ts.base.at(t)
	// today's level: a slow correction for "the whole day runs 10% hotter"
	mu := usual * ts.lvl
	x := float64(b.x0)
	m := math.Max(mu, tFloor)
	// robust: one wild minute cannot carry the CUSUM on its own
	xc := math.Min(x, tRho*m+4*math.Sqrt(ts.phi*tRho*m)+2)
	inc = (xc*math.Log(tRho) - m*(tRho-1)) / ts.phi

	b.mu = float32(mu)
	b.vr = float32(ts.phi * m)
	b.inc = float32(inc)

	x15 := ts.sum(t, 15, fx0)
	m15 := ts.sum(t, 15, fmu)
	// "elevated" keeps an open alert episode open. It must be significant at
	// night too (a relative margin alone is pure noise at 0.5 per minute,
	// and an episode that never closes would swallow the next burst).
	sd15 := math.Sqrt(ts.phi * math.Max(m15, 1))
	elevated = x15 > math.Max(1.25*m15, m15+2.5*sd15)+2

	// learn the usual level, but not from a burst: during a clear burst
	// nothing is learned, otherwise a winsorized value (a rare condition on
	// purpose: skipping ordinary high minutes would bias the level down)
	if x15 > math.Max(tFreeze*m15, m15+4*sd15)+4 && usual > 0 {
		return inc, elevated
	}
	xu := x
	if usual > 0 {
		xu = math.Min(x, mu+3*math.Sqrt(ts.phi*m)+1)
		if mu > 0.3 {
			z2 := math.Min((x-mu)*(x-mu)/mu, 25)
			ts.phi = math.Max(1, math.Min(5, ts.phi+0.002*(z2-ts.phi)))
		}
		if tLvl > 0 {
			ts.lvl += tLvl * ((xu+1)/(usual+1) - ts.lvl)
			ts.lvl = math.Max(0.7, math.Min(1.4, ts.lvl))
		}
	}
	ts.base.learn(k, f, xu)
	return inc, elevated
}

// Early detector settings. The CUSUM looks for a 2.5x shift: it ignores slow
// drifts of the background, so its fitted threshold can be low. Expected
// counts below 1 per minute are treated as 1 (night noise does not pay off).
// Today's level adapts over ~2 hours. Learning stops during a clear burst.
const (
	tRho    = 2.5
	tLvl    = 1.0 / 120
	tFloor  = 1.0
	tFreeze = 1.6
)

// earlyAlarm runs the alarm logic with threshold h; true means a new alarm.
func earlyAlarm(S *float64, open *bool, quiet *int, h, inc float64, elevated bool) bool {
	*S = math.Max(0, *S+inc)
	if *open {
		if elevated {
			*quiet = 0
		} else if *quiet++; *quiet >= Quiet {
			*open = false
			*S = 0
		}
		return false
	}
	if *S > h {
		*open, *quiet, *S = true, 0, 0
		return true
	}
	return false
}

// naiveAlarm: more than H raw messages in the last 5 minutes.
func naiveAlarm(open *bool, quiet *int, H, r5 int) bool {
	if *open {
		if 5*r5 > 4*H { // still above 80% of the threshold
			*quiet = 0
		} else if *quiet++; *quiet >= Quiet {
			*open = false
		}
		return false
	}
	if r5 > H {
		*open, *quiet = true, 0
		return true
	}
	return false
}

// ── calibration ──────────────────────────────────────────────────────────

// calRow is what calibration needs from one minute of history; none of it
// depends on the thresholds being fitted.
type calRow struct {
	inc  float32
	elev bool
	r5   int32
}

func countEarly(rows []calRow, h float64) int {
	var S float64
	var open bool
	var quiet, n int
	for _, r := range rows {
		if earlyAlarm(&S, &open, &quiet, h, float64(r.inc), r.elev) {
			n++
		}
	}
	return n
}

func countNaive(rows []calRow, H int) int {
	var open bool
	var quiet, n int
	for _, r := range rows {
		if naiveAlarm(&open, &quiet, H, int(r.r5)) {
			n++
		}
	}
	return n
}

// Both fits walk the threshold DOWN from "never fires" and stop at the first
// value that would exceed the allowance: the result is the most sensitive
// threshold such that it and every stricter one stay within budget on the
// history. (Alarm counts are not perfectly monotone in the threshold: an
// episode that never closes counts once. Walking down avoids that trap.)

// fitEarly fits one threshold for all topics (scaled by topic weight): the
// statistic is in the same units everywhere (log-likelihood ratio), so the
// history of every topic informs it. A per-topic fit with 3-4 allowed alarms
// is a noisy order statistic and overshoots the budget out of sample.
// Geometric steps of 4%, then bisection inside the last step.
func fitEarly(rows [NTopics][]calRow, scale [NTopics]float64, allowed int) float64 {
	count := func(h float64) int {
		n := 0
		for i := range rows {
			n += countEarly(rows[i], h*scale[i])
		}
		return n
	}
	good, bad := 4000.0, 0.0
	for h := good; h > 0.5; h /= 1.04 {
		if count(h) > allowed {
			bad = h
			break
		}
		good = h
	}
	if bad > 0 {
		for i := 0; i < 12; i++ {
			mid := (good + bad) / 2
			if count(mid) <= allowed {
				good = mid
			} else {
				bad = mid
			}
		}
	}
	return good
}

// weightScale makes topics that matter more to the client more sensitive:
// threshold x sqrt(average weight / weight), within [0.6, 2].
func weightScale(w [NTopics]float64) [NTopics]float64 {
	var out [NTopics]float64
	avg := 0.0
	for _, x := range w {
		avg += x / NTopics
	}
	for i, x := range w {
		out[i] = math.Max(0.6, math.Min(2, math.Sqrt(avg/math.Max(x, 1e-6))))
	}
	return out
}

// fitNaive: the same walk over integer H.
func fitNaive(rows []calRow, allowed int) (int, int) {
	top := 1
	for _, r := range rows {
		top = max(top, int(r.r5))
	}
	good := top
	for H := top; H >= 1; H-- {
		if countNaive(rows, H) > allowed {
			break
		}
		good = H
	}
	return good, countNaive(rows, good)
}

// topUpNaive: integer thresholds jump in steps, so per-topic fits can leave
// part of the allowance unused, which would make the naive detector stricter
// than it has to be. Lower thresholds one step at a time, cheapest step
// first, while the total stays within the allowance.
func topUpNaive(rows [NTopics][]calRow, H, cnt [NTopics]int, total int) ([NTopics]int, [NTopics]int) {
	sum := 0
	for _, c := range cnt {
		sum += c
	}
	for sum < total {
		best, bestH, bestC := -1, 0, 0
		for i := range rows {
			// next lower threshold that changes the count
			for h := H[i] - 1; h >= 1; h-- {
				c := countNaive(rows[i], h)
				if c == cnt[i] {
					continue
				}
				if sum-cnt[i]+c <= total && (best < 0 || c-cnt[i] < bestC-cnt[best]) {
					best, bestH, bestC = i, h, c
				}
				break
			}
		}
		if best < 0 {
			break
		}
		sum += bestC - cnt[best]
		H[best], cnt[best] = bestH, bestC
	}
	return H, cnt
}

// apportion splits total alarms between topics by weight (largest remainder),
// so both detectors get exactly the same allowance per topic.
func apportion(total int, w [NTopics]float64) [NTopics]int {
	var out [NTopics]int
	var rem [NTopics]float64
	sum, given := 0.0, 0
	for _, x := range w {
		sum += x
	}
	for i, x := range w {
		q := float64(total) * x / sum
		out[i] = int(q)
		rem[i] = q - float64(out[i])
		given += out[i]
	}
	for ; given < total; given++ {
		best := 0
		for i := 1; i < NTopics; i++ {
			if rem[i] > rem[best] {
				best = i
			}
		}
		out[best]++
		rem[best] = -1
	}
	return out
}
