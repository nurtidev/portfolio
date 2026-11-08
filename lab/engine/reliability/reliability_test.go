package reliability

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/nurtidev/portfolio/lab/engine/labapi"
)

// drain stops all faults and new arrivals and runs until the reliable side is
// idle. The naive side gets the same time but may still be digging through
// its own retry storm; that is a result, not a test failure.
func drain(t *testing.T, p *Pair) {
	t.Helper()
	p.Calm()
	p.SetRate(0)
	for i := 0; i < 40000; i++ {
		if p.Sim(Reliable).Quiescent() && (p.Sim(Naive).Quiescent() || i > 20000) {
			p.Sim(Naive).Audit()
			p.Sim(Reliable).Audit()
			return
		}
		p.Tick()
	}
	t.Fatalf("reliable side did not drain: %s", p.Sim(Reliable).dumpState())
}

func (s *Sim) dumpState() string {
	st := fmt.Sprintf("t=%d reqs=%d apiq=%d busy=%d outbox=%d pubs=%d queue=%d unacked=%d cmds=%d exec=%d replies=%d",
		s.now, len(s.reqs), len(s.apiQueue), len(s.apiBusy), len(s.outbox), len(s.pubs), len(s.queue), len(s.unacked), len(s.cmds), len(s.executing), len(s.replies))
	for _, w := range s.workers {
		st += fmt.Sprintf(" w%d:%s", w.idx+1, phaseNames[w.ph])
	}
	return st
}

// checkExactlyOnce asserts the reliable promise: every accepted operation was
// executed exactly once, and no operation was executed twice.
func checkExactlyOnce(t *testing.T, s *Sim, ctx string) {
	t.Helper()
	ex := s.Executions()
	for _, id := range s.AcceptedOps() {
		if ex[id] != 1 {
			t.Fatalf("%s: operation %d executed %d times, want exactly 1", ctx, id, ex[id])
		}
	}
	for id, n := range ex {
		if n > 1 {
			t.Fatalf("%s: operation %d executed %d times", ctx, id, n)
		}
	}
	if m := s.Metrics(); m.Lost != 0 || m.Dups != 0 || m.Reconcile != 0 {
		t.Fatalf("%s: metrics after drain: %+v", ctx, m)
	}
}

func quiet(seed uint64) *Pair {
	c := DefaultConfig()
	c.Seed = seed
	c.Rate = 0
	return NewPair(c)
}

// submitOne sends a single operation and returns its id.
func submitOne(p *Pair) int {
	id := p.nextOp
	p.nextOp++
	for _, s := range p.sims {
		s.Submit(id)
	}
	return id
}

func hasEvent(evs []Event, kind string) bool {
	for _, e := range evs {
		if e.Kind == kind {
			return true
		}
	}
	return false
}

func TestHappyPathBothExactlyOnce(t *testing.T) {
	p := NewPair(DefaultConfig())
	p.Run(600)
	drain(t, p)
	for _, m := range []Mode{Naive, Reliable} {
		s := p.Sim(m)
		if len(s.AcceptedOps()) < 20 {
			t.Fatalf("%v: too few operations: %d", m, len(s.AcceptedOps()))
		}
		checkExactlyOnce(t, s, m.String())
	}
}

// Each one-shot fault, applied to a single operation, against the promise.
func TestSingleFaults(t *testing.T) {
	cases := []struct {
		fault      Fault
		naiveDups  bool   // naive executes it twice
		reliableEv string // the safeguard that must show up in the reliable journal
	}{
		{CrashBeforeCmd, false, evLeaseRequeue},
		{CrashMidSend, false, evRecRequeue},
		{CrashAfterCmd, true, evRecExecuted},
		{CrashBeforeSave, true, evRecExecuted},
		{LinkDrop, true, evRecExecuted},
		{CmdLost, false, evRecRequeue},
		{DupDelivery, true, evSkipBusy},
		{ClientRetry, true, evDedupAPI},
	}
	for _, tc := range cases {
		t.Run(string(tc.fault), func(t *testing.T) {
			p := quiet(7)
			submitOne(p)
			var evs [2][]Event
			collect := func() {
				for m := range p.sims {
					evs[m] = append(evs[m], p.sims[m].TakeEvents()...)
				}
			}
			if tc.fault == ClientRetry {
				p.Run(10) // accepted, then the client repeats it
				p.Inject(ClientRetry)
			} else {
				p.Inject(tc.fault)
			}
			for i := 0; i < 400; i++ {
				p.Tick()
				collect()
			}
			drain(t, p)
			collect()

			checkExactlyOnce(t, p.Sim(Reliable), "reliable")
			if !hasEvent(evs[Reliable], tc.reliableEv) {
				t.Errorf("reliable journal has no %q: %+v", tc.reliableEv, evs[Reliable])
			}
			nm := p.Sim(Naive).Metrics()
			if tc.naiveDups && nm.Dups == 0 {
				t.Errorf("naive: expected a duplicate command, got %+v", nm)
			}
			if !tc.naiveDups && nm.Dups != 0 {
				t.Errorf("naive: unexpected duplicate, got %+v", nm)
			}
		})
	}
}

func TestBrokerOutage(t *testing.T) {
	p := quiet(3)
	p.SetBrokerDown(true)
	for i := 0; i < 5; i++ {
		submitOne(p)
		p.Run(5)
	}
	p.Run(30)
	n, r := p.Sim(Naive).Metrics(), p.Sim(Reliable).Metrics()
	if n.Lost != 5 {
		t.Errorf("naive should lose all 5 while the broker is down, lost=%d", n.Lost)
	}
	if r.Lost != 0 || r.Outbox != 5 {
		t.Errorf("reliable should keep 5 rows in the outbox, got %+v", r)
	}
	p.SetBrokerDown(false)
	drain(t, p)
	checkExactlyOnce(t, p.Sim(Reliable), "reliable")
	if got := p.Sim(Naive).Metrics().Lost; got != 5 {
		t.Errorf("naive losses are permanent, lost=%d", got)
	}
}

func TestSlowExternalSystem(t *testing.T) {
	p := quiet(5)
	p.SetExtSlow(true)
	submitOne(p)
	p.Run(300)
	p.SetExtSlow(false)
	drain(t, p)
	checkExactlyOnce(t, p.Sim(Reliable), "reliable")
	if p.Sim(Naive).Metrics().Dups == 0 {
		t.Error("naive: timeouts against a slow system should cause repeated commands")
	}
}

func TestSpikeRetryStorm(t *testing.T) {
	p := quiet(11)
	p.Inject(Spike)
	p.Run(400)
	drain(t, p)
	checkExactlyOnce(t, p.Sim(Reliable), "reliable")
	if p.Sim(Reliable).Metrics().Deduped == 0 {
		t.Error("reliable: a spike should cause client timeouts absorbed by the key")
	}
	if p.Sim(Naive).Metrics().Dups == 0 {
		t.Error("naive: client retries without a key should cause duplicates")
	}
}

// TestPropertyChaos is the main claim of the demo: across hundreds of random
// worlds (seed, workers, load, chaos intensity, manual faults and toggles at
// random moments) the reliable side never loses an accepted operation and
// never executes one twice, at any moment, and after the storm every
// accepted operation is executed exactly once. The naive side, on the same
// input, does both.
func TestPropertyChaos(t *testing.T) {
	seeds := 400
	if testing.Short() {
		seeds = 60
	}
	var naiveLost, naiveDups, reliableRec, ops int
	for seed := 1; seed <= seeds; seed++ {
		r := rand.New(rand.NewPCG(uint64(seed), 99))
		c := DefaultConfig()
		c.Seed = uint64(seed)
		c.Workers = 1 + r.IntN(MaxWorkers)
		c.Rate = 0.02 + r.Float64()*0.18
		p := NewPair(c)
		p.SetChaos(true, 0.02+r.Float64()*0.12)
		steps := 800 + r.IntN(1200)
		for i := 0; i < steps; i++ {
			switch x := r.IntN(400); {
			case x < 3:
				p.Inject(Faults[r.IntN(len(Faults))])
			case x == 3:
				p.SetBrokerDown(r.IntN(2) == 0)
			case x == 4:
				p.SetExtSlow(r.IntN(3) == 0)
			}
			p.Tick()
			if m := p.Sim(Reliable).Metrics(); m.Lost != 0 || m.Dups != 0 {
				t.Fatalf("seed %d tick %d: reliable broke the promise mid-run: %+v", seed, p.Now(), m)
			}
		}
		drain(t, p)
		checkExactlyOnce(t, p.Sim(Reliable), fmt.Sprintf("seed %d", seed))
		nm := p.Sim(Naive).Metrics()
		naiveLost += nm.Lost
		naiveDups += nm.Dups
		reliableRec += p.Sim(Reliable).Metrics().Reconciled
		ops += len(p.Sim(Reliable).AcceptedOps())
	}
	t.Logf("%d worlds, %d operations: reliable lost 0, duplicated 0, reconciled %d; naive lost %d, duplicated %d",
		seeds, ops, reliableRec, naiveLost, naiveDups)
	if naiveLost == 0 || naiveDups == 0 {
		t.Fatalf("the naive side should show both failure modes: lost=%d dups=%d", naiveLost, naiveDups)
	}
	if reliableRec == 0 {
		t.Fatal("chaos should exercise reconciliation")
	}
}

// The page relies on determinism: same seed and same commands, same frames.
func TestDeterministicFrames(t *testing.T) {
	run := func() []byte {
		id, err := labapi.Create(DemoName, []byte(`{"seed":9,"workers":4,"rate":0.1}`))
		if err != nil {
			t.Fatal(err)
		}
		defer labapi.Destroy(id)
		var all bytes.Buffer
		for i := 0; i < 300; i++ {
			if i%50 == 0 {
				if _, err := labapi.Command(id, "inject", []byte(`{"fault":"crash_after_cmd"}`)); err != nil {
					t.Fatal(err)
				}
			}
			if i == 100 {
				if _, err := labapi.Command(id, "chaos", []byte(`{"on":true}`)); err != nil {
					t.Fatal(err)
				}
			}
			b, err := labapi.Step(id, 2)
			if err != nil {
				t.Fatal(err)
			}
			all.Write(b)
		}
		return all.Bytes()
	}
	a, b := run(), run()
	if !bytes.Equal(a, b) {
		t.Fatal("same seed and commands produced different frames")
	}
}

func TestFrameShape(t *testing.T) {
	id, err := labapi.Create(DemoName, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer labapi.Destroy(id)
	b, err := labapi.Step(id, 120)
	if err != nil {
		t.Fatal(err)
	}
	var f Frame
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if f.T != 120 || f.View != "reliable" || len(f.Nodes.Workers) != 3 || len(f.Metrics) != 2 {
		t.Fatalf("unexpected frame: t=%d view=%s workers=%d", f.T, f.View, len(f.Nodes.Workers))
	}
	if _, err := labapi.Command(id, "inject", []byte(`{"fault":"nope"}`)); err == nil {
		t.Fatal("unknown fault must be an error")
	}
	if _, err := labapi.Command(id, "view", []byte(`{"view":"naive"}`)); err != nil {
		t.Fatal(err)
	}
	if len(b) > 16<<10 {
		t.Errorf("frame is %d bytes; keep it small, it crosses into JS every animation frame", len(b))
	}
}

// The wasm build encodes frames by hand (no reflection, ~1 MB smaller). It
// must stay equivalent to encoding/json over the struct tags.
func TestFrameJSONMatchesStdlib(t *testing.T) {
	p := NewPair(DefaultConfig())
	p.SetChaos(true, 0.2)
	for i := 0; i < 50; i++ {
		p.Run(17)
		if i == 10 {
			p.Inject(CrashAfterCmd)
			p.Inject(DupDelivery)
		}
		f := p.Frame()
		want, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if err := json.Unmarshal(f.JSON(), &a); err != nil {
			t.Fatalf("hand-written JSON does not parse: %v\n%s", err, f.JSON())
		}
		if err := json.Unmarshal(want, &b); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("tick %d: hand-written frame differs from encoding/json\nhand: %s\nstd:  %s", p.Now(), f.JSON(), want)
		}
	}
}
