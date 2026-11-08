package spikes

import (
	"math"

	"github.com/nurtidev/portfolio/lab/engine/labapi"
)

// Ev is a language-neutral event for the alert feed; the page renders
// "sp.ev.<k>" templates. Kinds:
//
//	alert     an alarm: d=naive|early, tr=1 if a real resonance, c=cause
//	          naive: n messages in 5 min, h threshold
//	          early: pct above usual, slot (minute of week of the usual level),
//	                 src independent publications in 15 min, n counted mentions,
//	                 acc growing 5-minute windows in a row
//	res_start a resonance started (user)
//	res_end   a resonance is over: e / nn delays of early / naive, -2 missed;
//	          b bit 1/2: naive/early was already in an alert episode at onset
//	planned   a press release was published (user)
//	dup       n messages of the topic delivered again
//	capped    a publication reached n copies: the early detector counts Cap
type Ev struct {
	K    string  `json:"k"`
	T    int     `json:"t"`
	Tp   int     `json:"tp"`
	ID   int     `json:"id,omitempty"`
	D    string  `json:"d,omitempty"`
	Tr   int     `json:"tr,omitempty"`
	C    string  `json:"c,omitempty"`
	Pct  int     `json:"pct,omitempty"`
	Slot int     `json:"slot,omitempty"`
	Src  int     `json:"src,omitempty"`
	Acc  int     `json:"acc,omitempty"`
	N    int     `json:"n,omitempty"`
	H    float64 `json:"h,omitempty"`
	E    int     `json:"e,omitempty"`
	NN   int     `json:"nn,omitempty"`
	B    int     `json:"b,omitempty"`
}

// Point is one minute of the chart for the selected topic, all as 5-minute
// sums: [t, v, r, b, c, f, s]
//
//	v  counted mentions, as the early detector saw them when deciding
//	r  raw messages that arrived (what the naive threshold counts)
//	b  usual level for this minute; c half-width of the usual corridor
//	f  live: the same as v but with late records added since;
//	   backtest: the final recorded value (also for the future part)
//	s  early detector's accumulated change, CUSUM / threshold
//
// Unknown values (the future in a backtest) are -1.
type Point [7]float64

// TopicView is the live status of one topic.
type TopicView struct {
	Pct int     `json:"pct"` // last 15 minutes vs usual, %
	Na  bool    `json:"na"`  // naive alert episode open
	Ea  bool    `json:"ea"`  // early alert episode open
	Res bool    `json:"res"` // a resonance is running (ground truth)
	S   float64 `json:"s"`   // CUSUM / threshold
}

// ActRes is an unresolved resonance: delays so far, -1 = not yet.
type ActRes struct {
	Tp int `json:"tp"`
	On int `json:"on"`
	E  int `json:"e"`
	N  int `json:"n"`
}

// Mark is an alarm inside the chart window (selected topic).
type Mark struct {
	T  int    `json:"t"`
	D  string `json:"d"`
	Tr bool   `json:"tr"`
}

// Span is ground truth inside the chart window: res | planned | dup.
type Span struct {
	K string `json:"k"`
	S int    `json:"s"`
	E int    `json:"e"`
}

type Cal struct {
	Days    int `json:"days"`
	Allowed int `json:"allowed"`
	Naive   int `json:"naive"`
	Early   int `json:"early"`
}

type Thr struct {
	Naive int     `json:"naive"`
	Early float64 `json:"early"`
}

type BTEp struct {
	Tp  int `json:"tp"`
	On  int `json:"on"`
	End int `json:"end"`
	E   int `json:"e"` // delay, -1 not yet, -2 missed
	N   int `json:"n"`
	B   int `json:"b"` // as in res_end
}

type BT struct {
	From int    `json:"from"`
	To   int    `json:"to"`
	Done bool   `json:"done"`
	Eps  []BTEp `json:"eps"`
}

type MPair struct {
	Naive Metrics `json:"naive"`
	Early Metrics `json:"early"`
}

// Frame is what the page gets after every Step or Command.
type Frame struct {
	T       int         `json:"t"`
	Mode    string      `json:"mode"`
	T0      int         `json:"t0"`
	Topic   int         `json:"topic"`
	Profile string      `json:"profile"`
	Budget  float64     `json:"budget"`
	Days    float64     `json:"days"`
	Cal     Cal         `json:"cal"`
	Thr     Thr         `json:"thr"`
	M       MPair       `json:"m"`
	Lead    Lead        `json:"lead"`
	Topics  []TopicView `json:"tp"`
	Act     []ActRes    `json:"act"`
	Win     [2]int      `json:"win"`
	Full    bool        `json:"full"`
	Pts     []Point     `json:"pts"`
	Marks   []Mark      `json:"marks"`
	Spans   []Span      `json:"spans"`
	Ev      []Ev        `json:"ev"`
	BT      *BT         `json:"bt,omitempty"`
}

const (
	chartPast  = 360 // live window: the last 6 hours
	btPast     = 300 // backtest window: 5 hours back …
	btAhead    = 60  // … and the hour the detector cannot see yet
	reviseSpan = 90  // late records revise up to this many minutes back
)

func round1(x float64) float64 { return math.Round(x*10) / 10 }
func round2(x float64) float64 { return math.Round(x*100) / 100 }

// frame builds the frame for topic; full sends the whole chart window,
// otherwise only the recent part that may have changed. Events are drained.
func (w *World) frame(mode string, topic int, full bool) Frame {
	t := w.now
	f := Frame{
		T: t, Mode: mode, T0: w.t0, Topic: topic,
		Profile: Profiles[w.prof].Name, Budget: w.budget,
		Days: math.Max(0, float64(t+1-w.t0)) / DayMin,
		M:    MPair{Naive: w.m[Naive], Early: w.m[Early]},
		Lead: w.lead,
		Full: full,
	}
	for i := range w.allowed {
		f.Cal.Allowed += w.allowed[i]
		f.Cal.Naive += w.calN[i]
		f.Cal.Early += w.calE[i]
	}
	f.Cal.Days = CalibDays
	f.Thr = Thr{Naive: w.tp[topic].H, Early: round2(w.tp[topic].h)}

	f.Topics = make([]TopicView, NTopics)
	for i := range w.tp {
		ts := &w.tp[i]
		x15, m15 := ts.sum(t, 15, fx0), ts.sum(t, 15, fmu)
		v := TopicView{Na: ts.nOpen, Ea: ts.eOpen, Res: w.activeAt(i, t)}
		if m15 > 0.5 {
			v.Pct = int(math.Round((x15/m15 - 1) * 100))
		}
		if ts.h > 0 {
			v.S = round2(math.Min(2, ts.S/ts.h))
		}
		f.Topics[i] = v
	}
	f.Act = []ActRes{}
	for _, r := range w.res {
		if !r.Resolved && r.On <= t {
			f.Act = append(f.Act, ActRes{Tp: r.Topic, On: r.On, E: r.Delay[Early], N: r.Delay[Naive]})
		}
	}

	// chart window
	lo, hi := t-chartPast, t
	if w.gen == nil {
		lo, hi = t-btPast, min(t+btAhead, w.to-1)
	}
	f.Win = [2]int{lo, hi}
	from := lo
	if !full {
		from = max(lo, t-reviseSpan)
	}
	ts := &w.tp[topic]
	f.Pts = make([]Point, 0, hi-from+1)
	for m := from; m <= hi; m++ {
		p := Point{float64(m), -1, -1, -1, -1, -1, -1}
		if m <= t {
			if ts.bin(m) == nil {
				continue
			}
			p[1] = ts.sum(m, 5, fx0)
			p[2] = ts.sum(m, 5, fr)
			p[3] = round1(ts.sum(m, 5, fmu))
			p[4] = round1(2.5 * math.Sqrt(ts.sum(m, 5, fvr)))
			p[5] = ts.sum(m, 5, fx)
			p[6] = round2(float64(ts.bin(m).s))
		}
		if w.gen == nil {
			p[5] = w.final(topic, m)
		}
		f.Pts = append(f.Pts, p)
	}

	f.Marks = []Mark{}
	for _, a := range w.alerts {
		if a.Topic == topic && a.T >= lo && a.T <= t {
			f.Marks = append(f.Marks, Mark{T: a.T, D: detNames[a.Det], Tr: a.True})
		}
	}
	f.Spans = []Span{}
	for _, r := range w.res {
		if r.Topic == topic && r.On <= t && r.End >= lo {
			f.Spans = append(f.Spans, Span{K: "res", S: r.On, E: min(r.End, t)})
		}
	}
	for _, p := range w.planned {
		if p.Topic == topic && p.T <= t && p.T >= lo {
			f.Spans = append(f.Spans, Span{K: "planned", S: p.T, E: p.T})
		}
	}
	for _, d := range w.dups {
		if d.Topic == topic && d.T <= t && d.T >= lo {
			f.Spans = append(f.Spans, Span{K: "dup", S: d.T, E: d.T})
		}
	}

	f.Ev = w.evs
	if f.Ev == nil {
		f.Ev = []Ev{}
	}
	w.evs = nil

	if w.gen == nil {
		bt := &BT{From: w.from, To: w.to, Done: w.Done(), Eps: []BTEp{}}
		for _, r := range w.res {
			if r.On > t {
				continue
			}
			ep := BTEp{Tp: r.Topic, On: r.On, End: r.End, E: r.Delay[Early], N: r.Delay[Naive], B: r.Busy}
			if r.Resolved || bt.Done {
				ep.E, ep.N = delayOr(ep.E), delayOr(ep.N)
			}
			bt.Eps = append(bt.Eps, ep)
		}
		f.BT = bt
	}
	return f
}

func (w *World) activeAt(topic, t int) bool {
	for _, r := range w.res {
		if r.Topic == topic && r.On <= t && t <= r.End {
			return true
		}
	}
	return false
}

// final is the recorded 5-minute value of the backtest data (display only:
// the detectors never read it).
func (w *World) final(topic, m int) float64 {
	s := 0.0
	for k := m - 4; k <= m; k++ {
		if k >= w.from && k < w.to {
			s += float64(w.finals[topic][k-w.from])
		} else if b := w.tp[topic].bin(k); b != nil && k < w.from {
			s += float64(b.x)
		}
	}
	return s
}

// JSON encodes the frame without reflection; a test checks it against
// encoding/json over the struct tags.
func (f Frame) JSON() []byte {
	var j labapi.JSON
	j.Obj().KInt("t", f.T).KStr("mode", f.Mode).KInt("t0", f.T0).KInt("topic", f.Topic).
		KStr("profile", f.Profile).KFloat("budget", f.Budget).KFloat("days", f.Days)
	j.Key("cal").Obj().KInt("days", f.Cal.Days).KInt("allowed", f.Cal.Allowed).KInt("naive", f.Cal.Naive).KInt("early", f.Cal.Early).EndObj()
	j.Key("thr").Obj().KInt("naive", f.Thr.Naive).KFloat("early", f.Thr.Early).EndObj()
	j.Key("m").Obj()
	j.Key("naive")
	f.M.Naive.write(&j)
	j.Key("early")
	f.M.Early.write(&j)
	j.EndObj()
	l := f.Lead
	j.Key("lead").Obj().KInt("n", l.N).KFloat("avg", l.Avg).KInt("last", l.Last).KBool("hasLast", l.HasLast).
		KInt("ahead", l.Ahead).KInt("earlyOnly", l.EarlyOnly).KInt("naiveOnly", l.NaiveOnly).EndObj()
	j.Key("tp").Arr()
	for _, v := range f.Topics {
		j.Obj().KInt("pct", v.Pct).KBool("na", v.Na).KBool("ea", v.Ea).KBool("res", v.Res).KFloat("s", v.S).EndObj()
	}
	j.EndArr()
	j.Key("act").Arr()
	for _, a := range f.Act {
		j.Obj().KInt("tp", a.Tp).KInt("on", a.On).KInt("e", a.E).KInt("n", a.N).EndObj()
	}
	j.EndArr()
	j.Key("win").Arr().Int(f.Win[0]).Int(f.Win[1]).EndArr()
	j.KBool("full", f.Full)
	j.Key("pts").Arr()
	for _, p := range f.Pts {
		j.Arr()
		for _, x := range p {
			j.Float(x)
		}
		j.EndArr()
	}
	j.EndArr()
	j.Key("marks").Arr()
	for _, m := range f.Marks {
		j.Obj().KInt("t", m.T).KStr("d", m.D).KBool("tr", m.Tr).EndObj()
	}
	j.EndArr()
	j.Key("spans").Arr()
	for _, s := range f.Spans {
		j.Obj().KStr("k", s.K).KInt("s", s.S).KInt("e", s.E).EndObj()
	}
	j.EndArr()
	j.Key("ev").Arr()
	for _, e := range f.Ev {
		j.Obj().KStr("k", e.K).KInt("t", e.T).KInt("tp", e.Tp)
		if e.ID != 0 {
			j.KInt("id", e.ID)
		}
		if e.D != "" {
			j.KStr("d", e.D)
		}
		if e.Tr != 0 {
			j.KInt("tr", e.Tr)
		}
		if e.C != "" {
			j.KStr("c", e.C)
		}
		for _, kv := range [...]struct {
			k string
			v int
		}{{"pct", e.Pct}, {"slot", e.Slot}, {"src", e.Src}, {"acc", e.Acc}, {"n", e.N}} {
			if kv.v != 0 {
				j.KInt(kv.k, kv.v)
			}
		}
		if e.H != 0 {
			j.KFloat("h", e.H)
		}
		if e.E != 0 {
			j.KInt("e", e.E)
		}
		if e.NN != 0 {
			j.KInt("nn", e.NN)
		}
		if e.B != 0 {
			j.KInt("b", e.B)
		}
		j.EndObj()
	}
	j.EndArr()
	if f.BT != nil {
		b := f.BT
		j.Key("bt").Obj().KInt("from", b.From).KInt("to", b.To).KBool("done", b.Done).Key("eps").Arr()
		for _, e := range b.Eps {
			j.Obj().KInt("tp", e.Tp).KInt("on", e.On).KInt("end", e.End).KInt("e", e.E).KInt("n", e.N).KInt("b", e.B).EndObj()
		}
		j.EndArr().EndObj()
	}
	j.EndObj()
	return j.Bytes()
}

func (m Metrics) write(j *labapi.JSON) {
	j.Obj().KInt("alerts", m.Alerts).KInt("fa", m.FA).KInt("tp", m.TP).KInt("caught", m.Caught).
		KInt("missed", m.Missed).KInt("last", m.Last).KFloat("avg", m.Avg).KInt("dups", m.Dups).EndObj()
}
