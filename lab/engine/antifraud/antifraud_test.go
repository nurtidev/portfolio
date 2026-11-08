package antifraud

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/nurtidev/portfolio/lab/engine/labapi"
)

// world returns a sim with the default population and the given seed.
func world(seed uint64) *Sim {
	c := DefaultConfig()
	c.Seed = seed
	return NewSim(c)
}

// randomWorld varies the population: family and office sizes, how many
// people sit behind the mobile operator IP, background rates.
func randomWorld(seed uint64, r *rand.Rand) *Sim {
	c := DefaultConfig()
	c.Seed = seed
	c.Solos = 10 + r.IntN(40)
	c.Mobile = 0.2 + r.Float64()*0.5
	c.Families = nil
	for i := 2 + r.IntN(5); i > 0; i-- {
		c.Families = append(c.Families, 2+r.IntN(4))
	}
	c.Offices = nil
	for i := 1 + r.IntN(3); i > 0; i-- {
		c.Offices = append(c.Offices, 4+r.IntN(12))
	}
	c.BuyRate = 0.15 + r.Float64()*0.3
	c.EdgeRate = 0.004 + r.Float64()*0.01
	return NewSim(c)
}

// collect runs n ticks and returns every event of both sides.
func collect(s *Sim, n int) [2][]Event {
	var out [2][]Event
	for i := 0; i < n; i++ {
		s.Tick()
		for m, sd := range s.sides {
			out[m] = append(out[m], sd.TakeEvents()...)
		}
	}
	return out
}

func caught(cs CampStats) bool { return cs.Stake > 0 && 2*cs.Saved >= cs.Stake }

func rate(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) / float64(b)
}

// Each attack alone, on many seeds: the graph stops most of it, naive rules
// pay the farm and the brute force in full.
func TestAttacks(t *testing.T) {
	for _, k := range []CampKind{CFarm, CPromo, CRing, CRereg} {
		t.Run(k.String(), func(t *testing.T) {
			var gCaught, nCaught, gSaved, gStake, nLeaked, nStake int
			const seeds = 60
			for seed := uint64(1); seed <= seeds; seed++ {
				s := world(seed)
				s.Run(20 + int(seed%40))
				c, err := s.Launch(k)
				if err != nil {
					t.Fatal(err)
				}
				s.Run(240)
				s.Finish()
				g, n := c.Stats[Graph][0], c.Stats[Naive][0]
				if g.Stake == 0 || g.Stake != n.Stake {
					t.Fatalf("seed %d: both sides must see the same stake: %+v vs %+v", seed, g, n)
				}
				if g.Held != 0 || g.Saved+g.Leaked != g.Stake {
					t.Fatalf("seed %d: graph books do not add up after Finish: %+v", seed, g)
				}
				if caught(g) {
					gCaught++
				}
				if caught(n) {
					nCaught++
				}
				gSaved += g.Saved
				gStake += g.Stake
				nLeaked += n.Leaked
				nStake += n.Stake
				if fb := s.Side(Graph).Metrics(0).FalseBlocks; fb > 1 {
					t.Errorf("seed %d: graph hard-blocked %d honest accounts during a %s attack", seed, fb, k)
				}
			}
			t.Logf("%s: graph caught %d/%d, saved %.0f%% of %d ₸; naive caught %d/%d, paid out %.0f%%",
				k, gCaught, seeds, 100*rate(gSaved, gStake), gStake, nCaught, seeds, 100*rate(nLeaked, nStake))
			min := map[CampKind]int{CFarm: seeds, CRing: seeds * 9 / 10, CRereg: seeds * 9 / 10, CPromo: seeds * 8 / 10}[k]
			if gCaught < min {
				t.Errorf("graph caught %s in %d of %d worlds, want at least %d", k, gCaught, seeds, min)
			}
			if (k == CFarm || k == CPromo) && nCaught != 0 {
				t.Errorf("naive rules should miss every %s (it stays under the per-IP and per-device limits), caught %d", k, nCaught)
			}
		})
	}
}

// Honest situations that look like attacks: the graph must not hard-block
// them; naive rules do.
func TestHonestLookalikes(t *testing.T) {
	cases := []struct {
		k         CampKind
		naiveHits bool // naive blocks at least one of the scenario's accounts
	}{
		{CFamily, true}, // the 4th account on the home tablet crosses the device limit
		{COffice, true}, // 9 people behind the office NAT
		{CFamRef, true},
	}
	for _, tc := range cases {
		t.Run(tc.k.String(), func(t *testing.T) {
			for seed := uint64(1); seed <= 40; seed++ {
				s := world(seed)
				s.Run(15)
				// walk through all families, including the one that joined recently
				for i := 0; i < int(seed%4); i++ {
					if _, err := s.Launch(tc.k); err != nil {
						t.Fatal(err)
					}
					s.Run(5)
				}
				c, err := s.Launch(tc.k)
				if err != nil {
					t.Fatal(err)
				}
				evs := collect(s, 200)
				s.Finish()
				evs[Graph] = append(evs[Graph], s.Side(Graph).TakeEvents()...)
				naiveHit := false
				for _, e := range evs[Graph] {
					if e.C == c.ID && (e.Act == "deny" || e.Act == "review" || e.K == "hold_cancel") {
						t.Fatalf("seed %d: graph hurt an honest %s: %+v", seed, tc.k, e)
					}
				}
				for _, e := range evs[Naive] {
					if e.C == c.ID && e.Act == "block" {
						naiveHit = true
					}
				}
				if tc.naiveHits && !naiveHit {
					t.Errorf("seed %d: naive rules let the honest %s through — the contrast on the page would be false", seed, tc.k)
				}
			}
		})
	}
}

// A referral between family members on the shared tablet is held, then paid.
func TestFamilyReferralIsHeldThenPaid(t *testing.T) {
	s := world(5)
	s.Run(10)
	c, _ := s.Launch(CFamRef)
	evs := collect(s, HoldTicks+30)
	var held, paid bool
	for _, e := range evs[Graph] {
		if e.C != c.ID {
			continue
		}
		held = held || (e.K == "ref" && e.Act == "hold")
		paid = paid || e.K == "hold_paid"
	}
	if !held || !paid {
		t.Fatalf("family referral: held=%v paid=%v, events %+v", held, paid, evs[Graph])
	}
}

// Holding a bonus buys time: a ring's early bonus that was only held is
// cancelled once the cluster gets a hard decision.
func TestHeldRingBonusIsCancelled(t *testing.T) {
	cancelled := 0
	for seed := uint64(1); seed <= 80; seed++ {
		s := world(seed)
		c, _ := s.Launch(CRing)
		for _, e := range collect(s, 300)[Graph] {
			if e.C == c.ID && e.K == "hold_cancel" {
				cancelled++
			}
		}
	}
	if cancelled == 0 {
		t.Fatal("no ring bonus was ever held and then cancelled")
	}
}

// TestPropertyRandomWorlds backs the page's main claim. Hundreds of random
// worlds (population, background rates, which attacks and honest lookalikes
// are launched and when): the graph keeps hard blocks of honest people below
// 2% in every world and stops most of the abuse; naive rules on the same
// events block a large share of families/offices/mobile users and pay out
// most of the abuse anyway.
func TestPropertyRandomWorlds(t *testing.T) {
	worlds := 300
	if testing.Short() {
		worlds = 60
	}
	type agg struct{ saved, stake, fb, active, shb, shared, fr, refused int }
	var tot [2]agg
	var farms, farmsG, farmsN, rings, ringsG int
	for seed := 1; seed <= worlds; seed++ {
		r := rand.New(rand.NewPCG(uint64(seed), 77))
		s := randomWorld(uint64(seed), r)
		steps := 400 + r.IntN(600)
		var camps []*Campaign
		for i := 0; i < steps; i++ {
			if r.IntN(70) == 0 {
				k := CampKind(r.IntN(int(numCamps)))
				if c, err := s.Launch(k); err == nil {
					camps = append(camps, c)
				}
			}
			s.Tick()
			for _, sd := range s.sides {
				for _, e := range sd.TakeEvents() {
					if sd.mode == Graph && e.Rf {
						t.Fatalf("seed %d: the graph side refused a purchase: %+v", seed, e)
					}
				}
			}
		}
		s.Run(HoldTicks)
		s.Finish()
		for m, sd := range s.sides {
			mt := sd.Metrics(0)
			a := &tot[m]
			a.saved += mt.Saved
			a.stake += mt.Saved + mt.Leaked
			a.fb += mt.FalseBlocks
			a.active += mt.Active
			a.shb += mt.SharedBlocked
			a.shared += mt.Shared
			a.fr += mt.Friction
			a.refused += mt.Refused
		}
		g := s.Side(Graph).Metrics(0)
		if fbr := rate(g.FalseBlocks, g.Active); fbr > 0.02 {
			t.Fatalf("seed %d: graph hard-blocked %.1f%% of honest accounts (%d of %d)", seed, 100*fbr, g.FalseBlocks, g.Active)
		}
		if g.Refused != 0 {
			t.Fatalf("seed %d: graph refused %d honest purchases", seed, g.Refused)
		}
		for _, c := range camps {
			switch c.Kind {
			case CFarm:
				farms++
				if caught(c.Stats[Graph][0]) {
					farmsG++
				}
				if caught(c.Stats[Naive][0]) {
					farmsN++
				}
			case CRing:
				rings++
				if caught(c.Stats[Graph][0]) {
					ringsG++
				}
			}
		}
	}
	n, g := tot[Naive], tot[Graph]
	t.Logf("%d worlds. graph: saved %.0f%% of abuse, hard-blocked %.2f%% of honest (%d/%d), extra checks %.2f%%, farms %d/%d, rings %d/%d",
		worlds, 100*rate(g.saved, g.stake), 100*rate(g.fb, g.active), g.fb, g.active, 100*rate(g.fr, g.active), farmsG, farms, ringsG, rings)
	t.Logf("naive: saved %.0f%% of abuse, blocked %.0f%% of honest (%.0f%% of families/offices/mobile), refused %d honest purchases, farms %d/%d",
		100*rate(n.saved, n.stake), 100*rate(n.fb, n.active), 100*rate(n.shb, n.shared), n.refused, farmsN, farms)

	if farms < 10 || rings < 10 {
		t.Fatalf("too few attacks launched: farms=%d rings=%d", farms, rings)
	}
	if rate(g.saved, g.stake) < 0.8 {
		t.Errorf("graph should stop at least 80%% of abusive money, got %.0f%%", 100*rate(g.saved, g.stake))
	}
	if rate(g.fb, g.active) > 0.005 {
		t.Errorf("graph hard blocks across all worlds should stay under 0.5%%, got %.2f%%", 100*rate(g.fb, g.active))
	}
	if farmsG < farms*95/100 || ringsG < rings*9/10 {
		t.Errorf("graph caught farms %d/%d, rings %d/%d", farmsG, farms, ringsG, rings)
	}
	if rate(n.shb, n.shared) < 0.3 || farmsN > farms/10 {
		t.Errorf("naive rules should both hurt shared households/offices (got %.0f%%) and miss farms (caught %d/%d)",
			100*rate(n.shb, n.shared), farmsN, farms)
	}
}

// TestNaiveThresholdsCannotWin: there is no setting of the naive limits that
// stops farms without cutting families, offices and mobile users. For every
// pair of limits, either at least 5% of honest people who share an
// identifier are blocked, or less than half of the farms are caught.
func TestNaiveThresholdsCannotWin(t *testing.T) {
	ips := []int{2, 3, 4, 5, 6, 8, 10, 15, 20, 30, 50}
	devs := []int{1, 2, 3, 4, 5, 6, 8, 10}
	worlds := 16
	if testing.Short() {
		worlds = 6
	}
	bestFB, bestCatch := 1.0, 0.0
	for _, ip := range ips {
		for _, dev := range devs {
			var shb, shared, farms, farmsCaught int
			for seed := 1; seed <= worlds; seed++ {
				r := rand.New(rand.NewPCG(uint64(seed), 5))
				s := randomWorld(uint64(seed), r)
				s.w.cfg.NaiveIP, s.w.cfg.NaiveDev = ip, dev
				s.Run(20)
				c, _ := s.Launch(CFarm)
				s.Run(300)
				m := s.Side(Naive).Metrics(0)
				shb += m.SharedBlocked
				shared += m.Shared
				farms++
				if caught(c.Stats[Naive][0]) {
					farmsCaught++
				}
			}
			fb, catch := rate(shb, shared), rate(farmsCaught, farms)
			if fb < 0.05 && catch >= 0.5 {
				t.Errorf("naive limits ip>%d dev>%d work: %.0f%% shared honest blocked, %.0f%% farms caught", ip, dev, 100*fb, 100*catch)
			}
			if catch >= 0.5 && fb < bestFB {
				bestFB = fb
			}
			if fb < 0.05 && catch > bestCatch {
				bestCatch = catch
			}
		}
	}
	t.Logf("naive, best case: to catch half the farms it blocks %.0f%% of shared honest accounts; keeping that under 5%% it catches %.0f%% of farms",
		100*bestFB, 100*bestCatch)
}

// The rule the demo is built around: denying a discount never blocks the
// purchase. Every graph decision keeps the purchase; only the naive Block
// refuses it.
func TestDenyDiscountNotPurchase(t *testing.T) {
	sd := newSide(Graph, 1)
	for act := Allow; act <= Block; act++ {
		for _, abuse := range []bool{false, true} {
			o := sd.resolve(Action{Kind: Newcomer, Value: NewcomerValue}, Decision{Act: act}, abuse)
			if o.refused != (act == Block) {
				t.Fatalf("%v: refused=%v", act, o.refused)
			}
			if act.Hard() && o.paid != 0 {
				t.Fatalf("%v paid the benefit", act)
			}
		}
	}
	// and in the simulation: the graph never decides Block, never refuses
	for seed := uint64(1); seed <= 40; seed++ {
		s := world(seed)
		for _, k := range []CampKind{CFarm, CPromo, CRing, CRereg, CFamily, COffice} {
			s.Launch(k)
		}
		evs := collect(s, 300)
		denied := 0
		for _, e := range evs[Graph] {
			if e.Act == "block" || e.Rf {
				t.Fatalf("seed %d: graph refused a purchase: %+v", seed, e)
			}
			if e.Act == "deny" || e.Act == "review" {
				denied++
			}
		}
		if denied == 0 {
			t.Fatalf("seed %d: the scenario should produce denials", seed)
		}
		if s.Side(Graph).Metrics(0).Refused != 0 {
			t.Fatalf("seed %d: graph refused honest purchases", seed)
		}
	}
}

// Quiet mode: decisions are recorded ("would"), nothing is applied.
func TestQuietMode(t *testing.T) {
	c := DefaultConfig()
	c.Quiet = true
	s := NewSim(c)
	s.Launch(CFarm)
	s.Launch(CRing)
	evs := collect(s, 300)
	s.Finish()
	for _, sd := range s.sides {
		a, d := sd.Metrics(0), sd.Metrics(1)
		if a.Saved != 0 || a.FalseBlocks != 0 || a.Refused != 0 || a.Friction != 0 {
			t.Fatalf("%v: quiet mode applied something: %+v", sd.mode, a)
		}
		if d.Saved == 0 {
			t.Fatalf("%v: quiet mode should record what it would have saved: %+v", sd.mode, d)
		}
	}
	for m := range evs {
		for _, e := range evs[m] {
			if !e.Q && (e.Rf || (e.Act != "" && e.Act != "allow")) {
				t.Fatalf("quiet event applied: %+v", e)
			}
		}
	}
	if s.Side(Naive).Metrics(1).FalseBlocks == 0 {
		t.Fatal("quiet naive should still show the honest accounts it would block")
	}
}

// Weights matter: a shared network never links accounts on its own, a
// device does.
func TestWeakNetworkDoesNotLink(t *testing.T) {
	s := world(1)
	w := s.w
	for _, g := range w.groups {
		if g.Kind != GOffice && g.Kind != GMobile {
			continue
		}
		var lone []int
		for _, id := range g.Members {
			if w.SharedKinds(w.Acc(id)) == 0 {
				lone = append(lone, id)
			}
		}
		for i := 1; i < len(lone); i++ {
			if w.Linked(lone[0], lone[i]) {
				t.Fatalf("%v %d: accounts %d and %d share only a network but are linked", g.Kind, g.Idx, lone[0], lone[i])
			}
		}
	}
	for _, g := range w.families() {
		for _, id := range g.Members[1:] {
			if !w.Linked(g.Members[0], id) {
				t.Fatalf("family %d: members should be linked through the tablet or the card", g.Idx)
			}
		}
	}
}

// The page relies on determinism: same seed and commands, same frames.
func TestDeterministicFrames(t *testing.T) {
	run := func() []byte {
		id, err := labapi.Create(DemoName, []byte(`{"seed":9}`))
		if err != nil {
			t.Fatal(err)
		}
		defer labapi.Destroy(id)
		var all bytes.Buffer
		cmds := map[int]string{5: "farm", 40: "promo", 70: "ring", 90: "rereg", 110: "family", 120: "office", 130: "famref"}
		for i := 0; i < 300; i++ {
			if k, ok := cmds[i]; ok {
				if _, err := labapi.Command(id, "attack", []byte(`{"kind":"`+k+`"}`)); err != nil {
					t.Fatal(err)
				}
			}
			if i == 150 {
				labapi.Command(id, "quiet", []byte(`{"on":true}`))
			}
			if i == 200 {
				b, err := labapi.Command(id, "inspect", []byte(`{"a":1001}`))
				if err != nil {
					t.Fatal(err)
				}
				all.Write(b)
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

func TestCommands(t *testing.T) {
	id, err := labapi.Create(DemoName, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer labapi.Destroy(id)
	b, err := labapi.Step(id, 30)
	if err != nil {
		t.Fatal(err)
	}
	var f Frame
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if f.T != 30 || f.View != "graph" || !f.Add.Full || len(f.Add.A) < 50 || len(f.M) != 2 {
		t.Fatalf("unexpected first frame: t=%d view=%s full=%v accounts=%d", f.T, f.View, f.Add.Full, len(f.Add.A))
	}
	for _, bad := range [][2]string{{"attack", `{"kind":"nope"}`}, {"view", `{"view":"x"}`}, {"inspect", `{"a":1}`}, {"nope", ``}} {
		if _, err := labapi.Command(id, bad[0], []byte(bad[1])); err == nil {
			t.Fatalf("%s %s must be an error", bad[0], bad[1])
		}
	}
	b, err = labapi.Command(id, "inspect", []byte(`{"a":1005}`))
	if err != nil {
		t.Fatal(err)
	}
	var in struct {
		Inspect struct {
			A  int   `json:"a"`
			Cl []int `json:"cl"`
		} `json:"inspect"`
	}
	if err := json.Unmarshal(b, &in); err != nil || in.Inspect.A != 1005 || len(in.Inspect.Cl) == 0 {
		t.Fatalf("inspect: %v %s", err, b)
	}
	b, _ = labapi.Command(id, "reset", []byte(`{"seed":3}`))
	json.Unmarshal(b, &f)
	if f.Epoch != 1 || !f.Add.Full || f.T != 0 || f.Seed != 3 {
		t.Fatalf("reset: epoch=%d full=%v t=%d", f.Epoch, f.Add.Full, f.T)
	}
	for i := 0; i < 4; i++ {
		labapi.Command(id, "attack", []byte(`{"kind":"farm"}`))
	}
	if _, err := labapi.Command(id, "attack", []byte(`{"kind":"farm"}`)); err == nil {
		t.Fatal("a 4th concurrent farm should be refused")
	}
	b, _ = labapi.Step(id, 40)
	if len(b) > 64<<10 {
		t.Errorf("a busy frame is %d bytes; keep frames small", len(b))
	}
}

// The wasm build encodes frames by hand. It must stay equivalent to
// encoding/json over the struct tags.
func TestFrameJSONMatchesStdlib(t *testing.T) {
	s := world(3)
	for i := 0; i < 60; i++ {
		switch i {
		case 2:
			s.Launch(CFarm)
		case 10:
			s.Launch(CRing)
			s.Launch(CPromo)
		case 30:
			s.quiet = true
			s.Launch(CRereg)
			s.Launch(CFamRef)
		}
		s.Run(9)
		f := s.Frame()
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
			t.Fatalf("tick %d: hand-written frame differs from encoding/json\nhand: %s\nstd:  %s", s.Now(), f.JSON(), want)
		}
	}
}

func TestWorldIsBounded(t *testing.T) {
	s := world(1)
	for i := 0; i < 400; i++ {
		for k := CFarm; k < numCamps; k++ {
			s.Launch(k)
		}
		s.Run(3)
	}
	if n := len(s.w.accs); n > MaxAccounts {
		t.Fatalf("world grew to %d accounts", n)
	}
	_ = fmt.Sprint()
}
