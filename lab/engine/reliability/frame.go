package reliability

import (
	"strconv"

	"github.com/nurtidev/portfolio/lab/engine/labapi"
)

// Frame is what the page gets after every Step or Command. Counters and
// events come for both sides; the moving parts (tokens, nodes) only for the
// side being shown.
type Frame struct {
	T       int                `json:"t"`
	TickMS  int                `json:"tickMs"`
	View    string             `json:"view"`
	Metrics map[string]Metrics `json:"m"`
	Events  map[string][]Event `json:"ev"`
	Armed   map[Fault]int      `json:"armed"`
	Toggles Toggles            `json:"toggles"`
	Nodes   Nodes              `json:"nodes"`
	Tokens  []Token            `json:"tok"`
}

// Toggles are the persistent switches, as the engine sees them (manual or
// caused by chaos).
type Toggles struct {
	BrokerUp bool    `json:"brokerUp"`
	ExtSlow  bool    `json:"extSlow"`
	Chaos    bool    `json:"chaos"`
	Paused   bool    `json:"paused"`
	Rate     float64 `json:"rate"`
	Workers  int     `json:"workers"`
	Seed     uint64  `json:"seed"`
}

// Nodes are the static boxes of the diagram with their live state.
type Nodes struct {
	APIQueue  int          `json:"apiq"`
	Outbox    int          `json:"outbox"`
	Tasks     int          `json:"tasks"` // tasks not finished yet
	Reconcile int          `json:"rec"`
	Queue     int          `json:"queue"`
	Executing int          `json:"exec"`
	Workers   []WorkerView `json:"workers"`
}

// WorkerView: S is idle | busy | down; Ph is the phase name (see phaseNames);
// P is progress through the phase, 0..1 (restart progress when down).
type WorkerView struct {
	S    string  `json:"s"`
	Ph   string  `json:"ph"`
	Task string  `json:"task,omitempty"`
	P    float64 `json:"p"`
}

// Token is something moving along an edge between two diagram nodes, from
// tick S to tick E. The page interpolates the position. K marks the kind:
// "" normal, "retry" a resend, "dup" a duplicate or redelivered message,
// "lost" a command that will not arrive, "drop" a reply that will not arrive.
type Token struct {
	ID   string `json:"id"`
	From string `json:"f"`
	To   string `json:"to"`
	S    int    `json:"s"`
	E    int    `json:"e"`
	K    string `json:"k,omitempty"`
}

// Frame builds the current frame and drains pending events of both sides.
func (p *Pair) Frame() Frame {
	v := p.sims[p.view]
	f := Frame{
		T:       p.Now(),
		TickMS:  TickMS,
		View:    p.view.String(),
		Metrics: map[string]Metrics{},
		Events:  map[string][]Event{},
		Armed:   v.Armed(),
		Toggles: Toggles{
			BrokerUp: v.brokerUp(), ExtSlow: v.extSlow(), Chaos: p.chaosOn, Paused: p.paused,
			Rate: p.cfg.Rate, Workers: len(v.workers), Seed: p.cfg.Seed,
		},
	}
	for _, s := range p.sims {
		f.Metrics[s.mode.String()] = s.Metrics()
		ev := s.TakeEvents()
		if ev == nil {
			ev = []Event{}
		}
		f.Events[s.mode.String()] = ev
	}
	f.Nodes, f.Tokens = v.view()
	if f.Tokens == nil {
		f.Tokens = []Token{}
	}
	return f
}

// JSON encodes the frame without reflection (see labapi.JSON). The output is
// equivalent to encoding/json with the struct tags above; a test checks that.
func (f Frame) JSON() []byte {
	var j labapi.JSON
	j.Obj().KInt("t", f.T).KInt("tickMs", f.TickMS).KStr("view", f.View)
	j.Key("m").Obj()
	for _, mode := range []Mode{Naive, Reliable} {
		if m, ok := f.Metrics[mode.String()]; ok {
			j.Key(mode.String())
			m.write(&j)
		}
	}
	j.EndObj()
	j.Key("ev").Obj()
	for _, mode := range []Mode{Naive, Reliable} {
		evs, ok := f.Events[mode.String()]
		if !ok {
			continue
		}
		j.Key(mode.String()).Arr()
		for _, e := range evs {
			j.Obj().KInt("t", e.T).KStr("k", e.Kind).KStr("l", e.Level)
			if e.Task != "" {
				j.KStr("task", e.Task)
			}
			if e.W != 0 {
				j.KInt("w", e.W)
			}
			if e.N != 0 {
				j.KInt("n", e.N)
			}
			j.EndObj()
		}
		j.EndArr()
	}
	j.EndObj()
	j.Key("armed").Obj()
	for _, fl := range Faults {
		if n := f.Armed[fl]; n > 0 {
			j.KInt(string(fl), n)
		}
	}
	j.EndObj()
	t := f.Toggles
	j.Key("toggles").Obj().KBool("brokerUp", t.BrokerUp).KBool("extSlow", t.ExtSlow).KBool("chaos", t.Chaos).
		KBool("paused", t.Paused).KFloat("rate", t.Rate).KInt("workers", t.Workers).Key("seed").Uint(t.Seed).EndObj()
	n := f.Nodes
	j.Key("nodes").Obj().KInt("apiq", n.APIQueue).KInt("outbox", n.Outbox).KInt("tasks", n.Tasks).
		KInt("rec", n.Reconcile).KInt("queue", n.Queue).KInt("exec", n.Executing)
	j.Key("workers").Arr()
	for _, w := range n.Workers {
		j.Obj().KStr("s", w.S).KStr("ph", w.Ph)
		if w.Task != "" {
			j.KStr("task", w.Task)
		}
		j.KFloat("p", w.P).EndObj()
	}
	j.EndArr().EndObj()
	j.Key("tok").Arr()
	for _, k := range f.Tokens {
		j.Obj().KStr("id", k.ID).KStr("f", k.From).KStr("to", k.To).KInt("s", k.S).KInt("e", k.E)
		if k.K != "" {
			j.KStr("k", k.K)
		}
		j.EndObj()
	}
	j.EndArr()
	j.EndObj()
	return j.Bytes()
}

func (m Metrics) write(j *labapi.JSON) {
	j.Obj().KInt("accepted", m.Accepted).KInt("done", m.Done).KInt("lost", m.Lost).KInt("dups", m.Dups).
		KInt("rec", m.Reconcile).KInt("recd", m.Reconciled).KInt("dedup", m.Deduped).KInt("inflight", m.InFlight).
		KFloat("p95", m.P95).KInt("outbox", m.Outbox).KInt("queue", m.Queue).KInt("apiq", m.APIQueue).
		KInt("executing", m.Executing).EndObj()
}

func workerNode(i int) string { return "w" + string(rune('1'+i)) }

func (s *Sim) view() (Nodes, []Token) {
	m := s.Metrics()
	n := Nodes{APIQueue: m.APIQueue, Outbox: m.Outbox, Reconcile: m.Reconcile, Queue: m.Queue, Executing: m.Executing}
	for _, t := range s.tasks {
		if t.status != stDone && t.status != stFailed {
			n.Tasks++
		}
	}
	for _, w := range s.workers {
		wv := WorkerView{S: "busy", Ph: phaseNames[w.ph]}
		switch w.ph {
		case phIdle:
			wv.S = "idle"
		case phDown:
			wv.S = "down"
		}
		if w.m != nil {
			wv.Task = w.m.task.label()
		}
		if d := w.until - w.since; d > 0 && w.ph != phIdle {
			wv.P = min(1, float64(s.now-w.since)/float64(d))
		}
		n.Workers = append(n.Workers, wv)
	}

	var tok []Token
	for _, r := range s.reqs {
		k := ""
		if r.attempt > 1 {
			k = "retry"
		}
		tok = append(tok, Token{ID: strconv.Itoa(r.op.id), From: "client", To: "api", S: r.sentAt, E: r.arriveAt, K: k})
	}
	for _, p := range s.pubs {
		from := "api"
		if p.row != nil {
			from = "relay"
		}
		tok = append(tok, Token{ID: p.task.label(), From: from, To: "broker", S: p.sentAt, E: p.arriveAt})
	}
	for _, w := range s.workers {
		if w.ph == phRecv && w.m != nil {
			k := ""
			if w.m.dup {
				k = "dup"
			}
			tok = append(tok, Token{ID: w.m.task.label(), From: "broker", To: workerNode(w.idx), S: w.since, E: w.until, K: k})
		}
	}
	for _, c := range s.cmds {
		k := ""
		switch {
		case c.lost:
			k = "lost"
		case c.attempt > 1:
			k = "retry"
		}
		tok = append(tok, Token{ID: c.task.label(), From: workerNode(c.worker), To: "ext", S: c.sentAt, E: c.arriveAt, K: k})
	}
	for _, r := range s.replies {
		k := ""
		if r.lost {
			k = "drop"
		}
		tok = append(tok, Token{ID: r.cmd.task.label(), From: "ext", To: workerNode(r.cmd.worker), S: r.sentAt, E: r.arriveAt, K: k})
	}
	return n, tok
}
