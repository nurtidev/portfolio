// Package spikes is demo 02 of the lab: early detection of a growing burst
// ("resonance") in a stream of mentions, compared with a plain threshold at
// the same false-alarm budget.
//
// The world is synthetic: mentions of a company in the press and social
// media, split into five topics. The background has a daily and a weekly
// rhythm, noise, scheduled press releases that get reprinted everywhere
// (a false burst) and late records. On top of it the user starts a
// resonance: many independent people start talking about one topic, slowly
// at first and then as an avalanche.
//
// Two detectors read the same stream:
//
//   - naive: "more than H messages in the last 5 minutes" (H is constant);
//   - early: deviation from the usual level for this topic at this hour of
//     this kind of day, accumulated with CUSUM, counting each publication at
//     most Cap times (reprints do not add up) and every message once (by id).
//
// Both thresholds are fitted by the same procedure on the same 14 days of
// history to the same budget of false alarms per day. Time is in minutes
// (1 tick = 1 minute of model time); minute 0 is a Monday 00:00.
package spikes

import (
	"math"
	"math/rand/v2"
)

const (
	NTopics = 5
	DayMin  = 1440
	WeekMin = 7 * DayMin

	Cap   = 3  // mentions of one publication that count for the early detector
	Quiet = 45 // minutes without elevation that close an alert episode
	Grace = 60 // an alarm up to Grace minutes after a resonance still counts as caught

	CalibFrom = 7 * DayMin  // first week only warms up the baseline
	CalibTo   = 21 * DayMin // 14 days of history fit both thresholds
	CalibDays = (CalibTo - CalibFrom) / DayMin
	LiveStart = 22*DayMin + 15*60 // the live stream starts on a Tuesday, 15:00

	BTFrom = 25 * DayMin // backtest: recorded Friday 00:00 …
	BTTo   = 28 * DayMin // … to Monday 00:00

	pendN = 256 // ring of pending deliveries by arrival minute (max lead 40+30+60)
)

// Topics: stable ids used by the page for its strings.
var Topics = [NTopics]string{"prices", "service", "app", "delivery", "fraud"}

// Profile is a client: how much each topic weighs for it. The weight sets
// the topic's volume in the client's stream and its share of the false-alarm
// budget.
type Profile struct {
	Name string
	W    [NTopics]float64
}

var Profiles = []Profile{
	{"bank", [NTopics]float64{0.22, 0.20, 0.26, 0.04, 0.28}},
	{"shop", [NTopics]float64{0.28, 0.20, 0.12, 0.32, 0.08}},
	{"telecom", [NTopics]float64{0.30, 0.28, 0.24, 0.06, 0.12}},
}

func profileIndex(name string) (int, bool) {
	for i, p := range Profiles {
		if p.Name == name {
			return i, true
		}
	}
	return 0, false
}

// level is the topic's original-publication rate per minute at the daily peak.
func level(w float64) float64 { return 2 + 10*w }

func gauss(h, mu, s float64) float64 { d := (h - mu) / s; return math.Exp(-d * d) }

var weekFactor = [7]float64{1, 1.02, 1, 0.98, 0.93, 0.62, 0.55}

// Season is the expected activity at minute t relative to the daily peak:
// quiet nights, a working-day plateau, an evening wave; weekends are lower
// and start later.
func Season(t int) float64 {
	dow := (t / DayMin) % 7
	h := float64(t%DayMin) / 60
	if dow >= 5 {
		h -= 1.2
	}
	v := 0.06 + 0.70*gauss(h, 12.8, 3.3) + 0.50*gauss(h, 20.3, 2.0) + 0.30*gauss(h, 9.3, 1.4)
	return v / 0.76 * weekFactor[dow]
}

// Event is one delivered message: a publication or a reprint of one.
// T is when it was published, A when it reached us (A >= T: late records).
type Event struct {
	ID    uint64
	Story uint32 // the publication it belongs to (reprints share it)
	T, A  int32
	Topic uint8
}

// resShape is a resonance: a logistic build-up of independent publications,
// a plateau and a decay.
type resShape struct {
	topic                      int
	on                         int
	amp, tau0, rise, plat, dec float64
	base                       float64 // logistic value at τ=0, subtracted so it starts at zero
}

func newRes(r *rand.Rand, topic, on int, lvl float64) resShape {
	s := resShape{
		topic: topic, on: on,
		amp:  lvl * (4.5 + r.Float64()),
		tau0: 72 + 16*r.Float64(),
		rise: tRise + 4*r.Float64(),
		plat: 25,
		dec:  35,
	}
	s.base = 1 / (1 + math.Exp(s.tau0/s.rise))
	return s
}

func (s resShape) peakEnd() float64 { return s.tau0 + 2.5*s.rise + s.plat }

// End is the last minute that belongs to the resonance (ground truth).
func (s resShape) End() int { return s.on + int(s.peakEnd()+3*s.dec) }

// rate of extra original publications per minute at minute t.
func (s resShape) rate(t int) float64 {
	tau := float64(t - s.on)
	if tau < 0 {
		return 0
	}
	pe := s.peakEnd()
	if tau <= pe {
		l := 1/(1+math.Exp(-(tau-s.tau0)/s.rise)) - s.base
		return s.amp * math.Max(0, l)
	}
	if tau > pe+3*s.dec {
		return 0
	}
	l := 1/(1+math.Exp(-(pe-s.tau0)/s.rise)) - s.base
	return s.amp * l * math.Exp(-(tau-pe)/s.dec)
}

// Gen produces the stream minute by minute. Background and planned news come
// from bg; whatever the user adds (resonances, extra press releases) from ex,
// so the background is identical whatever the user does.
type Gen struct {
	lvl     [NTopics]float64
	bg, ex  *rand.Rand
	nextID  uint64
	story   [NTopics]uint32
	pend    [pendN][]Event
	dayLvl  [NTopics]float64
	ar      [NTopics]float64
	day     int
	res     []resShape
	planned []Planned // news published (drained by the world)
}

// Planned is a press release: published once, reprinted everywhere.
type Planned struct {
	Topic, T int
	User     bool
}

func NewGen(seed uint64, prof Profile) *Gen {
	g := &Gen{
		bg:  rand.New(rand.NewPCG(seed, 0x5eed01)),
		ex:  rand.New(rand.NewPCG(seed, 0x5eed02)),
		day: -1,
	}
	for i := range g.lvl {
		g.lvl[i] = level(prof.W[i])
	}
	return g
}

func poisson(r *rand.Rand, lam float64) int {
	if lam <= 0 {
		return 0
	}
	if lam < 30 {
		l, p, k := math.Exp(-lam), 1.0, 0
		for {
			p *= r.Float64()
			if p <= l {
				return k
			}
			k++
		}
	}
	n := int(math.Round(lam + math.Sqrt(lam)*r.NormFloat64()))
	return max(n, 0)
}

// geometric draws the number of reprints with the given mean.
func geometric(r *rand.Rand, mean float64) int {
	p := mean / (1 + mean)
	k := 0
	for k < 200 && r.Float64() < p {
		k++
	}
	return k
}

// delay: 90% of messages arrive within the minute, the rest 2..60 minutes late.
func delay(r *rand.Rand) int {
	if r.Float64() < 0.9 {
		return 0
	}
	return min(60, 2+int(r.ExpFloat64()*10))
}

func (g *Gen) emit(r *rand.Rand, topic int, story uint32, t int) {
	a := t + delay(r)
	g.nextID++
	e := Event{ID: g.nextID, Story: story, T: int32(t), A: int32(a), Topic: uint8(topic)}
	g.pend[a%pendN] = append(g.pend[a%pendN], e)
}

// publish adds one original publication at minute t and its reprints.
func (g *Gen) publish(r *rand.Rand, topic, t int, reprints float64) {
	g.story[topic]++
	s := g.story[topic]
	g.emit(r, topic, s, t)
	for k := geometric(r, reprints); k > 0; k-- {
		g.emit(r, topic, s, t+1+min(40, int(r.ExpFloat64()*5)))
	}
}

// pressRelease: one publication reprinted 25..70 times within ~40 minutes,
// plus 0..2 independent follow-ups.
func (g *Gen) pressRelease(r *rand.Rand, topic, t int, user bool) {
	g.planned = append(g.planned, Planned{Topic: topic, T: t, User: user})
	g.story[topic]++
	s := g.story[topic]
	g.emit(r, topic, s, t)
	for k := 25 + r.IntN(46); k > 0; k-- {
		g.emit(r, topic, s, t+min(40, int(r.ExpFloat64()*5)))
	}
	for k := r.IntN(3); k > 0; k-- {
		g.publish(r, topic, t+5+r.IntN(25), 1.4)
	}
}

// StartRes schedules a resonance in topic starting at minute on.
func (g *Gen) StartRes(topic, on int) resShape {
	s := newRes(g.ex, topic, on, g.lvl[topic])
	g.res = append(g.res, s)
	return s
}

// PressRelease schedules a user press release at minute t.
func (g *Gen) PressRelease(topic, t int) { g.pressRelease(g.ex, topic, t, true) }

// Minute generates what is published at minute t and returns everything that
// arrives at t. The returned slice is valid until the next call.
func (g *Gen) Minute(t int) []Event {
	if d := t / DayMin; d != g.day {
		g.day = d
		for i := range g.dayLvl {
			g.dayLvl[i] = math.Exp(tDayNoise * g.bg.NormFloat64())
		}
	}
	season := Season(t)
	dow, h := (t/DayMin)%7, t%DayMin
	for i := 0; i < NTopics; i++ {
		g.ar[i] = 0.97*g.ar[i] + tAR*g.bg.NormFloat64()
		lam := g.lvl[i] * season * g.dayLvl[i] * math.Exp(g.ar[i])
		for k := poisson(g.bg, lam); k > 0; k-- {
			g.publish(g.bg, i, t, 1.4)
		}
		// scheduled press releases: about one in three working days per topic
		if dow < 5 && h >= 9*60 && h < 19*60 && g.bg.Float64() < 0.35/600 {
			g.pressRelease(g.bg, i, t, false)
		}
	}
	for _, s := range g.res {
		if lam := s.rate(t); lam > 0 {
			for k := poisson(g.ex, lam); k > 0; k-- {
				g.publish(g.ex, s.topic, t, 1.8)
			}
		}
	}
	// drop finished resonances (keeps the slice short; order preserved)
	keep := g.res[:0]
	for _, s := range g.res {
		if t <= s.End()+60 {
			keep = append(keep, s)
		}
	}
	g.res = keep

	slot := t % pendN
	out := g.pend[slot]
	g.pend[slot] = g.pend[slot][:0:0] // the caller keeps out; start a fresh slot
	return out
}

// TakePlanned drains press releases published so far.
func (g *Gen) TakePlanned() []Planned {
	p := g.planned
	g.planned = nil
	return p
}

// Background noise: each day of each topic runs hotter or cooler by ~8%,
// and a slow wobble (~8%, half an hour) rides on top. Resonances rise over
// tRise..tRise+4 minutes per e-fold.
const (
	tDayNoise = 0.08
	tAR       = 0.02
	tRise     = 12.0
)
