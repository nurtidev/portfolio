package spikes

import (
	"bytes"
	"encoding/json"
	"math"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/nurtidev/portfolio/lab/engine/labapi"
)

// runResonances starts n resonances one after another in random topics at
// random moments (each after the previous one is resolved) and runs until
// the last one is resolved. act is called every minute (may be nil).
func runResonances(w *World, r *rand.Rand, n int, act func(w *World)) {
	step := func(k int) {
		for i := 0; i < k; i++ {
			w.Tick()
			if act != nil {
				act(w)
			}
		}
	}
	for k := 0; k < n; k++ {
		step(120 + r.IntN(720))
		for w.anyActive() {
			step(1)
		}
		w.StartRes(r.IntN(NTopics))
	}
	for w.anyActive() {
		step(1)
	}
}

func (w *World) anyActive() bool {
	for _, r := range w.res {
		if !r.Resolved {
			return true
		}
	}
	return false
}

// The page relies on determinism: same seed and commands, same frames.
func TestDeterministicFrames(t *testing.T) {
	run := func() []byte {
		id, err := labapi.Create(DemoName, []byte(`{"seed":3,"profile":"shop","budget":2,"topic":1}`))
		if err != nil {
			t.Fatal(err)
		}
		defer labapi.Destroy(id)
		var all bytes.Buffer
		cmds := map[int][2]string{
			5:   {"res", `{}`},
			40:  {"planned", `{}`},
			60:  {"redeliver", `{}`},
			80:  {"topic", `{"i":3}`},
			90:  {"skip", `{"to":180}`},
			120: {"mode", `{"m":"backtest"}`},
			160: {"end", `{}`},
		}
		for i := 0; i < 200; i++ {
			if c, ok := cmds[i]; ok {
				b, err := labapi.Command(id, c[0], []byte(c[1]))
				if err != nil {
					t.Fatal(c[0], err)
				}
				all.Write(b)
			}
			b, err := labapi.Step(id, 7)
			if err != nil {
				t.Fatal(err)
			}
			all.Write(b)
		}
		return all.Bytes()
	}
	if a, b := run(), run(); !bytes.Equal(a, b) {
		t.Fatal("same seed and commands produced different frames")
	}
}

// The wasm build encodes frames by hand; it must match encoding/json.
func TestFrameJSONMatchesStdlib(t *testing.T) {
	check := func(f Frame) {
		t.Helper()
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
			t.Fatalf("t=%d: hand-written frame differs from encoding/json\nhand: %s\nstd:  %s", f.T, f.JSON(), want)
		}
	}
	w := NewLive(5, 0, 1)
	w.StartRes(2)
	for i := 0; i < 40; i++ {
		w.Run(9)
		switch i {
		case 3:
			w.PressRelease(2)
		case 8:
			w.Redeliver(2)
		}
		check(w.frame("live", 2, i%5 == 0))
	}
	w.Run(400)
	check(w.frame("live", 2, true))
	b := NewBacktest(BTSeed, 1, 0.5, -1)
	for i := 0; i < 12; i++ {
		b.Run(370)
		check(b.frame("backtest", i%NTopics, true))
	}
}

func TestFrameShapeAndCommands(t *testing.T) {
	id, err := labapi.Create(DemoName, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer labapi.Destroy(id)
	b, err := labapi.Step(id, 5)
	if err != nil {
		t.Fatal(err)
	}
	var f Frame
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if f.Mode != "live" || f.Topic != 2 || len(f.Topics) != NTopics || f.T != LiveStart+4 {
		t.Fatalf("unexpected frame: mode=%s topic=%d t=%d", f.Mode, f.Topic, f.T)
	}
	if !f.Full || len(f.Pts) < chartPast {
		t.Fatalf("first frame must carry the whole chart, got %d points", len(f.Pts))
	}
	if b, _ = labapi.Step(id, 1); len(b) > 8<<10 {
		t.Errorf("incremental frame is %d bytes; it crosses into JS every animation frame", len(b))
	}
	for _, bad := range [][2]string{{"topic", `{"i":9}`}, {"profile", `{"p":"x"}`}, {"budget", `{"b":0}`}, {"mode", `{"m":"x"}`}, {"nope", `{}`}} {
		if _, err := labapi.Command(id, bad[0], []byte(bad[1])); err == nil {
			t.Errorf("%s %s must be an error", bad[0], bad[1])
		}
	}
	if _, err := labapi.Create(DemoName, []byte(`{"budget":-1}`)); err == nil {
		t.Error("negative budget must be rejected")
	}
}

// Calibration: both detectors get the same allowance on the same history
// and use it.
func TestCalibrationSameBudget(t *testing.T) {
	for _, budget := range []float64{0.5, 1, 2, 4} {
		for p := range Profiles {
			w := NewLive(uint64(11+p), p, budget)
			allowed, cn, ce := w.Calib()
			var ta, tn, te int
			for i := range allowed {
				ta += allowed[i]
				tn += cn[i]
				te += ce[i]
			}
			if want := int(budget*CalibDays + 0.5); ta != want {
				t.Errorf("allowance %d, want %d", ta, want)
			}
			if te > ta || tn > ta || te < ta-1 || tn < ta-2 {
				t.Errorf("budget %.1f %s: history alarms naive %d early %d, allowance %d", budget, Profiles[p].Name, tn, te, ta)
			}
		}
	}
}

// Out of sample: on a fresh week without resonances both detectors stay
// near the budget they were fitted to; the early one is not "earlier" by
// spending more false alarms.
func TestFalseAlarmsOutOfSample(t *testing.T) {
	var fa, weekend [2]int
	days := 0.0
	for seed := uint64(1); seed <= 20; seed++ {
		w := NewLive(seed, int(seed%3), 1)
		w.Run(7 * DayMin)
		days += 7
		fa[Naive] += w.M(Naive).FA
		fa[Early] += w.M(Early).FA
		for _, a := range w.Alerts() {
			if (a.T/DayMin)%7 >= 5 {
				weekend[a.Det]++
			}
		}
	}
	n, e := float64(fa[Naive])/days, float64(fa[Early])/days
	t.Logf("false alarms per day, budget 1: naive %.2f, early %.2f; on weekends: naive %d, early %d of %d weekend days", n, e, weekend[Naive], weekend[Early], 40)
	// the page explains the backtest (Fri-Sun) with this: the naive threshold
	// spends its budget at weekday peaks, the early one across the week
	if weekend[Naive] >= weekend[Early] {
		t.Errorf("weekend false alarms: naive %d, early %d", weekend[Naive], weekend[Early])
	}
	if e > 1.3*n || e > 2 || n > 2 {
		t.Fatalf("false alarms out of sample: naive %.2f/day, early %.2f/day (budget 1)", n, e)
	}
}

// The main claim: at the same budget the early detector raises the alarm
// earlier on average, misses no more, and raises one alarm per resonance.
func TestEarlyLeadsAtEqualBudget(t *testing.T) {
	var lead, both, ahead, miss, nmiss, total int
	var busy [2]int // misses where the detector was already in an alert episode
	for seed := uint64(1); seed <= 24; seed++ {
		w := NewLive(seed, int(seed%3), 1)
		runResonances(w, rand.New(rand.NewPCG(seed, 77)), 6, nil)
		for _, r := range w.Res() {
			total++
			e, n := r.Delay[Early], r.Delay[Naive]
			if e < 0 {
				miss++
				if r.Busy&2 != 0 {
					busy[Early]++
				}
			}
			if n < 0 {
				nmiss++
				if r.Busy&1 != 0 {
					busy[Naive]++
				}
			}
			if e >= 0 && n >= 0 {
				both++
				lead += n - e
				if n > e {
					ahead++
				}
			}
			k := 0
			for _, a := range w.Alerts() {
				if a.Det == Early && a.Topic == r.Topic && a.T >= r.On && a.T <= r.End+Grace {
					k++
				}
			}
			if k > 1 {
				t.Errorf("seed %d: %d early alarms for one resonance in topic %d", seed, k, r.Topic)
			}
		}
	}
	avg := float64(lead) / float64(both)
	t.Logf("%d resonances: mean lead %.1f min, early ahead in %d of %d, missed: early %d (%d already alerting), naive %d (%d)", total, avg, ahead, both, miss, busy[Early], nmiss, busy[Naive])
	if avg < 8 {
		t.Errorf("mean lead %.1f min, want >= 8", avg)
	}
	if float64(ahead) < 0.7*float64(both) {
		t.Errorf("early ahead in %d of %d, want >= 70%%", ahead, both)
	}
	if miss > nmiss || miss*25 > total {
		t.Errorf("early missed %d, naive %d of %d", miss, nmiss, total)
	}
}

// Redelivery (same message ids again) changes nothing for the early
// detector: the same alarms at the same minutes. The naive counter counts
// the copies and raises extra alarms.
func TestRedeliveryChangesNothing(t *testing.T) {
	extra := 0
	for seed := uint64(1); seed <= 10; seed++ {
		a := NewLive(seed, int(seed%3), 1)
		b := NewLive(seed, int(seed%3), 1)
		runResonances(a, rand.New(rand.NewPCG(seed, 5)), 4, nil)
		sent := 0
		runResonances(b, rand.New(rand.NewPCG(seed, 5)), 4, func(w *World) {
			if w.now%97 == 0 {
				sent += w.Redeliver((w.now / 97) % NTopics)
			}
		})
		ea, eb := earlyAlerts(a), earlyAlerts(b)
		if !reflect.DeepEqual(ea, eb) {
			t.Fatalf("seed %d: redelivery changed the early detector's alarms\nwithout: %v\nwith:    %v", seed, ea, eb)
		}
		if sent == 0 || b.M(Early).Dups != sent {
			t.Fatalf("seed %d: sent %d copies, early dropped %d", seed, sent, b.M(Early).Dups)
		}
		extra += b.M(Naive).Alerts - a.M(Naive).Alerts
	}
	t.Logf("naive: %d extra alarms caused by redelivery over 10 worlds", extra)
	if extra <= 0 {
		t.Fatal("redelivery should fool the naive counter at least sometimes (else this test proves nothing)")
	}
}

func earlyAlerts(w *World) [][2]int {
	var out [][2]int
	for _, a := range w.Alerts() {
		if a.Det == Early {
			out = append(out, [2]int{a.Topic, a.T})
		}
	}
	return out
}

// A press release reprinted 25..70 times is not a wave: the early detector
// counts each publication at most Cap times. Checked at the working-day noon
// (scheduled releases) and at 03:00 (where a flood of copies against ~1
// message per minute would carry any count-based statistic).
func TestPressReleaseIsNotAWave(t *testing.T) {
	for _, at := range []int{11 * 60, 3 * 60} {
		var hits [2]int
		n := 0
		for seed := uint64(1); seed <= 30; seed++ {
			w := NewLive(seed, int(seed%3), 1)
			w.RunTo(23*DayMin + at) // Wednesday
			topic := int(seed % NTopics)
			before := len(w.Alerts())
			w.PressRelease(topic)
			w.Run(60)
			for d := 0; d < 2; d++ {
				for _, a := range w.Alerts()[before:] {
					if a.Det == d && a.Topic == topic {
						hits[d]++
						break
					}
				}
			}
			n++
		}
		t.Logf("%d press releases at %02d:00: alarm within an hour — naive %d, early %d", n, at/60, hits[Naive], hits[Early])
		if hits[Early]*10 > n || (at == 11*60 && hits[Early] >= hits[Naive]) {
			t.Fatalf("press releases at %02d:00: naive %d, early %d alarms of %d", at/60, hits[Naive], hits[Early], n)
		}
	}
}

// A resonance must not teach the detector that bursts are normal: the usual
// level for the same hour next day stays where it was (learning pauses
// during a clear burst).
func TestBurstDoesNotPoisonBaseline(t *testing.T) {
	worst := 0.0
	for seed := uint64(1); seed <= 10; seed++ {
		a := NewLive(seed, int(seed%3), 1)
		b := NewLive(seed, int(seed%3), 1)
		at := 23*DayMin + 10*60
		a.RunTo(at)
		b.RunTo(at)
		a.StartRes(int(seed % NTopics))
		next := at + DayMin + 2*60
		a.RunTo(next)
		b.RunTo(next)
		i := int(seed % NTopics)
		_, _, ua := a.tp[i].base.at(next)
		_, _, ub := b.tp[i].base.at(next)
		worst = math.Max(worst, math.Abs(ua/ub-1))
	}
	t.Logf("usual level the day after a resonance: worst shift %.1f%%", worst*100)
	if worst > 0.05 {
		t.Fatalf("a resonance shifted next day's usual level by %.0f%%", worst*100)
	}
}

// No look-ahead: delete every delivery that arrived after minute cut; every
// estimate and alarm up to cut stays exactly the same.
func TestNoLookahead(t *testing.T) {
	type row struct {
		x0, x int32
		mu, s float32
		S     float64
		open  bool
	}
	record := func(cut int) (map[[2]int]row, []Alert) {
		w := NewBacktest(BTSeed, 0, 1, cut)
		rows := map[[2]int]row{}
		w.trace = func(t, topic int, b *bin, S float64, open bool) {
			rows[[2]int{t, topic}] = row{x0: b.x0, x: b.x, mu: b.mu, s: b.s, S: S, open: open}
		}
		w.RunTo(BTTo - 1)
		return rows, w.Alerts()
	}
	full, fullAl := record(-1)
	for _, cut := range []int{BTFrom + 3*60 + 40, BTFrom + 14*60, BTFrom + DayMin + 11*60, BTFrom + 2*DayMin + 19*60 + 50} {
		part, partAl := record(cut)
		differs := false
		for k, r := range full {
			p, ok := part[k]
			if !ok {
				t.Fatalf("cut %d: minute %d missing", cut, k[0])
			}
			if k[0] <= cut {
				// x (with late records) may still grow after t; what the
				// detector used at t (x0, mu, S, open) may not change
				p.x, r.x = 0, 0
				if p != r {
					t.Fatalf("cut %d: minute %d topic %d changed after deleting the future: %+v vs %+v", cut, k[0], k[1], r, p)
				}
			} else if p != r {
				differs = true
			}
		}
		for i := 0; i < len(fullAl) && fullAl[i].T <= cut; i++ {
			if i >= len(partAl) || fullAl[i] != partAl[i] {
				t.Fatalf("cut %d: alarm %+v changed", cut, fullAl[i])
			}
		}
		if !differs {
			t.Fatalf("cut %d: deleting the future changed nothing even after the cut — the test is vacuous", cut)
		}
	}
}

// The backtest scenario shown on the page: the early detector catches every
// scheduled resonance, and is ahead wherever both caught it.
func TestBacktestScenario(t *testing.T) {
	w := NewBacktest(BTSeed, 0, 1, -1)
	w.RunTo(BTTo)
	if !w.Done() {
		t.Fatal("backtest did not finish")
	}
	for _, r := range w.Res() {
		e, n := r.Delay[Early], r.Delay[Naive]
		t.Logf("topic %d at %d: early %d, naive %d (busy %d)", r.Topic, r.On%DayMin, e, n, r.Busy)
		if e < 0 || (n >= 0 && n <= e) {
			t.Errorf("topic %d: early %d, naive %d", r.Topic, e, n)
		}
	}
}

// Where the gain is: by time of day. At night and in the evening the plain
// threshold (fitted to the daytime peak) has a lot of slack; at the weekday
// midday peak it is the better detector — the page says so.
func TestLeadByTimeOfDay(t *testing.T) {
	lead := func(hour int) (float64, int, int) {
		sum, n, ahead := 0, 0, 0
		for seed := uint64(1); seed <= 4; seed++ {
			for topic := 0; topic < NTopics; topic++ {
				w := NewLive(seed, int(seed%3), 1)
				w.RunTo(23*DayMin + hour*60 - 1) // Wednesday
				w.StartRes(topic)
				for w.anyActive() {
					w.Tick()
				}
				if r := w.Res()[0]; r.Delay[Early] >= 0 && r.Delay[Naive] >= 0 {
					sum += r.Delay[Naive] - r.Delay[Early]
					n++
					if r.Delay[Naive] > r.Delay[Early] {
						ahead++
					}
				}
			}
		}
		return float64(sum) / float64(n), ahead, n
	}
	for _, c := range []struct {
		hour     int
		min, max float64
	}{{3, 15, 1e9}, {7, 15, 1e9}, {12, -1e9, 0}, {15, 8, 1e9}, {22, 15, 1e9}} {
		l, a, n := lead(c.hour)
		t.Logf("onset Wed %02d:00: mean lead %.1f min, early ahead in %d of %d", c.hour, l, a, n)
		if l < c.min || l > c.max {
			t.Errorf("onset %02d:00: lead %.1f outside [%g, %g]", c.hour, l, c.min, c.max)
		}
	}
}
