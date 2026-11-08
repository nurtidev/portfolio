package antifraud

import "github.com/nurtidev/portfolio/lab/engine/labapi"

// Frame is what the page gets after every Step or Command. The graph is sent
// incrementally: Add carries only what appeared since the previous frame
// (Add.Full: the page must drop what it has and start over).
type Frame struct {
	T        int                   `json:"t"`
	Epoch    int                   `json:"epoch"`
	View     string                `json:"view"`
	Quiet    bool                  `json:"quiet"`
	Paused   bool                  `json:"paused"`
	Seed     uint64                `json:"seed"`
	NaiveIP  int                   `json:"naiveIp"`
	NaiveDev int                   `json:"naiveDev"`
	FamFree  int                   `json:"famFree"` // families that can take an honest family scenario now
	M        map[string][2]Metrics `json:"m"`       // side → [applied, decided]
	Ev       map[string][]Event    `json:"ev"`
	Add      Additions             `json:"add"`
	Camps    []CampView            `json:"camps"`
}

// Additions are new graph elements.
type Additions struct {
	Full bool        `json:"full"`
	G    []GroupView `json:"g"`
	A    []AccView   `json:"a"`
	X    []IdentView `json:"x"`
	E    [][2]int    `json:"e"` // [account id, ident id]
}

// GroupView: K is the ground-truth kind (family, farm...), I its number.
type GroupView struct {
	ID int    `json:"id"`
	K  string `json:"k"`
	I  int    `json:"i"`
}

// AccView is an account node.
type AccView struct {
	ID int `json:"id"`
	G  int `json:"g"`
}

// IdentView is an identifier node; K is dev | card | phone | net.
type IdentView struct {
	ID int    `json:"id"`
	K  string `json:"k"`
}

// CampView is a campaign with its money per side (applied, or decided in
// quiet mode).
type CampView struct {
	ID    int       `json:"id"`
	K     string    `json:"k"`
	G     int       `json:"g"`
	On    bool      `json:"on"`
	N     int       `json:"n"`
	Naive CampStats `json:"naive"`
	Graph CampStats `json:"graph"`
}

// Frame builds the current frame and drains events and graph additions.
func (s *Sim) Frame() Frame {
	w := s.w
	f := Frame{
		T: w.now, Epoch: s.epoch, View: s.view.String(), Quiet: s.quiet, Paused: s.paused, Seed: s.cfg.Seed,
		NaiveIP: w.cfg.NaiveIP, NaiveDev: w.cfg.NaiveDev, FamFree: w.freeFamilies(),
		M: map[string][2]Metrics{}, Ev: map[string][]Event{},
	}
	k := 0
	if s.quiet {
		k = 1
	}
	for _, sd := range s.sides {
		ms := [2]Metrics{sd.m[0], sd.m[1]}
		for j := range ms {
			for _, c := range w.camps {
				if !c.Kind.Abuse() {
					continue
				}
				ms[j].Attacks++
				if cs := c.Stats[sd.mode][j]; cs.Stake > 0 && 2*cs.Saved >= cs.Stake {
					ms[j].Caught++
				}
			}
		}
		f.M[sd.mode.String()] = ms
		ev := sd.TakeEvents()
		if ev == nil {
			ev = []Event{}
		}
		f.Ev[sd.mode.String()] = ev
	}
	for _, c := range w.camps {
		f.Camps = append(f.Camps, CampView{
			ID: c.ID, K: c.Kind.String(), G: c.Group, On: c.On(w.now), N: len(c.Accounts()),
			Naive: c.Stats[Naive][k], Graph: c.Stats[Graph][k],
		})
	}
	if f.Camps == nil {
		f.Camps = []CampView{}
	}
	gs, as, xs, es, full := w.TakeAdditions()
	f.Add = Additions{Full: full, G: []GroupView{}, A: []AccView{}, X: []IdentView{}, E: es}
	if f.Add.E == nil {
		f.Add.E = [][2]int{}
	}
	for _, id := range gs {
		g := w.Group(id)
		f.Add.G = append(f.Add.G, GroupView{ID: g.ID, K: g.Kind.String(), I: g.Idx})
	}
	for _, id := range as {
		f.Add.A = append(f.Add.A, AccView{ID: id, G: w.Acc(id).Group})
	}
	for _, id := range xs {
		f.Add.X = append(f.Add.X, IdentView{ID: id, K: w.Ident(id).Kind.String()})
	}
	return f
}

// JSON encodes the frame without reflection (see labapi.JSON). The output is
// equivalent to encoding/json with the struct tags above; a test checks it.
func (f Frame) JSON() []byte {
	var j labapi.JSON
	j.Obj().KInt("t", f.T).KInt("epoch", f.Epoch).KStr("view", f.View).KBool("quiet", f.Quiet).
		KBool("paused", f.Paused).Key("seed").Uint(f.Seed).KInt("naiveIp", f.NaiveIP).KInt("naiveDev", f.NaiveDev).
		KInt("famFree", f.FamFree)
	j.Key("m").Obj()
	for _, m := range []Mode{Naive, Graph} {
		if ms, ok := f.M[m.String()]; ok {
			j.Key(m.String()).Arr()
			ms[0].write(&j)
			ms[1].write(&j)
			j.EndArr()
		}
	}
	j.EndObj()
	j.Key("ev").Obj()
	for _, m := range []Mode{Naive, Graph} {
		evs, ok := f.Ev[m.String()]
		if !ok {
			continue
		}
		j.Key(m.String()).Arr()
		for i := range evs {
			evs[i].write(&j)
		}
		j.EndArr()
	}
	j.EndObj()
	a := f.Add
	j.Key("add").Obj().KBool("full", a.Full)
	j.Key("g").Arr()
	for _, g := range a.G {
		j.Obj().KInt("id", g.ID).KStr("k", g.K).KInt("i", g.I).EndObj()
	}
	j.EndArr().Key("a").Arr()
	for _, x := range a.A {
		j.Obj().KInt("id", x.ID).KInt("g", x.G).EndObj()
	}
	j.EndArr().Key("x").Arr()
	for _, x := range a.X {
		j.Obj().KInt("id", x.ID).KStr("k", x.K).EndObj()
	}
	j.EndArr().Key("e").Arr()
	for _, e := range a.E {
		j.Arr().Int(e[0]).Int(e[1]).EndArr()
	}
	j.EndArr().EndObj()
	j.Key("camps").Arr()
	for _, c := range f.Camps {
		j.Obj().KInt("id", c.ID).KStr("k", c.K).KInt("g", c.G).KBool("on", c.On).KInt("n", c.N)
		j.Key("naive")
		c.Naive.write(&j)
		j.Key("graph")
		c.Graph.write(&j)
		j.EndObj()
	}
	j.EndArr()
	j.EndObj()
	return j.Bytes()
}

func (m Metrics) write(j *labapi.JSON) {
	j.Obj().KInt("saved", m.Saved).KInt("leaked", m.Leaked).KInt("held", m.Held).KInt("hden", m.HonestDenied).
		KInt("fb", m.FalseBlocks).KInt("fr", m.Friction).KInt("active", m.Active).KInt("shared", m.Shared).
		KInt("shb", m.SharedBlocked).KInt("rf", m.Refused).KInt("rfv", m.RefusedValue).
		KInt("caught", m.Caught).KInt("attacks", m.Attacks).KInt("n", m.Decided).EndObj()
}

func (c CampStats) write(j *labapi.JSON) {
	j.Obj().KInt("stake", c.Stake).KInt("saved", c.Saved).KInt("leaked", c.Leaked).KInt("held", c.Held).EndObj()
}

func (l Links) write(j *labapi.JSON) {
	j.Obj().KInt("n", l.N).KInt("dev", l.Dev).KInt("card", l.Card).KInt("phone", l.Phone).EndObj()
}

func (e *Event) write(j *labapi.JSON) {
	j.Obj().KInt("t", e.T).KStr("k", e.K).KStr("l", e.L)
	if e.A != 0 {
		j.KInt("a", e.A)
	}
	if e.G != 0 {
		j.KInt("g", e.G)
	}
	if e.Inv != 0 {
		j.KInt("inv", e.Inv)
	}
	if e.Act != "" {
		j.KStr("act", e.Act)
	}
	if e.S != 0 {
		j.KInt("s", e.S)
	}
	if e.V != 0 {
		j.KInt("v", e.V)
	}
	if e.SMS != 0 {
		j.KInt("sms", e.SMS)
	}
	if e.Rf {
		j.KBool("rf", true)
	}
	if e.Q {
		j.KBool("q", true)
	}
	if e.X {
		j.KBool("x", true)
	}
	if e.C != 0 {
		j.KInt("c", e.C)
	}
	if e.CK != "" {
		j.KStr("ck", e.CK)
	}
	if e.Ln != nil {
		j.Key("ln")
		e.Ln.write(j)
	}
	if len(e.R) > 0 {
		j.Key("r").Arr()
		for _, r := range e.R {
			j.Obj().KStr("c", r.Code).KInt("n", r.N).KInt("p", r.P).EndObj()
		}
		j.EndArr()
	}
	j.EndObj()
}

// Inspect describes one account for the page: its cluster (graph view), the
// accounts naive rules lump it with (same network or device), and the last
// decision of each side.
func (s *Sim) Inspect(id int) []byte {
	w := s.w
	acc := w.Acc(id)
	var j labapi.JSON
	j.Obj().Key("inspect").Obj().KInt("a", id).KInt("g", acc.Group).KInt("age", w.now-acc.Created)
	j.Key("cl").Arr()
	for _, b := range w.Cluster(id) {
		j.Int(b)
	}
	j.EndArr()
	j.Key("nb").Arr()
	m := w.mark()
	for _, x := range acc.IDs {
		idn := w.Ident(x)
		if idn.Kind != Network && idn.Kind != Device {
			continue
		}
		for _, b := range idn.Accs {
			if !w.stamp2(b-FirstAccount, m) {
				j.Int(b)
			}
		}
	}
	j.EndArr()
	j.Key("xs").Arr()
	for _, x := range acc.IDs {
		j.Int(x)
	}
	j.EndArr()
	j.Key("ln")
	w.ClusterLinks(id).write(&j)
	j.KInt("weak", w.SameNetwork(acc)).KInt("ip", w.MaxOn(acc, Network)).KInt("dev", w.MaxOn(acc, Device))
	for _, sd := range s.sides {
		st := sd.state(id)
		d := sd.last[id-FirstAccount]
		j.Key(sd.mode.String()).Obj().KStr("worst", st.worst.String()).KStr("act", d.Act.String()).KInt("s", d.Score)
		j.Key("r").Arr()
		for _, r := range d.Why {
			j.Obj().KStr("c", r.Code).KInt("n", r.N).KInt("p", r.P).EndObj()
		}
		j.EndArr().EndObj()
	}
	j.EndObj().EndObj()
	return j.Bytes()
}
