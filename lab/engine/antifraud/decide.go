package antifraud

import "math/rand/v2"

// Mode selects the decision side.
type Mode uint8

const (
	Naive Mode = iota // block by accounts per IP / per device
	Graph             // linked-account graph + scoring + action ladder
)

func (m Mode) String() string {
	if m == Graph {
		return "graph"
	}
	return "naive"
}

// ParseMode accepts "naive" or "graph".
func ParseMode(s string) (Mode, bool) {
	switch s {
	case "naive":
		return Naive, true
	case "graph":
		return Graph, true
	}
	return Naive, false
}

// Act is a decision, mildest first.
type Act uint8

const (
	Allow  Act = iota // let it through
	Hold              // pay the bonus later, after the order is delivered
	Step              // extra check (SMS code); fail → no discount, purchase still goes
	Deny              // no discount / bonus, the purchase goes at full price
	Review            // as Deny, and the cluster goes to an analyst
	Block             // naive only: the account is blocked, the purchase refused
)

var actStr = [...]string{"allow", "hold", "sms", "deny", "review", "block"}

func (a Act) String() string { return actStr[a] }

// Hard: the person does not get what they came for.
func (a Act) Hard() bool { return a >= Deny }

// Score thresholds of the ladder (0..100).
const (
	ScoreSoft   = 30 // hold a referral bonus, or ask for an SMS code
	ScoreDeny   = 60 // deny the benefit, keep the purchase
	ScoreReview = 85 // deny and open a case
)

// HoldTicks: a held bonus is paid this long after the decision unless the
// cluster gets a hard decision meanwhile ("after the order is delivered").
const HoldTicks = 90

// Chance to pass the SMS step-up: an honest person has their phone; farms
// run on virtual numbers that the check partly recognises.
const (
	SMSPassHonest = 0.96
	SMSPassAbuse  = 0.4
)

// Points of the graph score. Each is one explainable reason.
const (
	PtsNewc30   = 35 // a new account; a linked account used the newcomer discount within 30 days
	PtsNewc1h   = 15 // per linked account that asked for the newcomer discount within the hour (cap 45)
	CapNewc1h   = 45
	PtsYoung    = 15 // 3+ linked accounts created within the hour
	PtsMulti    = 20 // linked through two kinds of strong identifiers (e.g. device and card)
	PtsWeak     = 5  // 5+ other accounts on the same network: weak, never decides alone
	PtsFails    = 10 // per invalid promo attempt of the cluster within 30 min (from 3, cap 70)
	CapFails    = 70
	PtsSelfRef  = 45 // inviter and friend are linked
	PtsRefPay   = 15 // ... through a card or phone
	PtsRef24    = 20 // per referral bonus in the cluster within 24 h (cap 40)
	CapRef24    = 40
	PtsCaseOpen = 25 // the cluster has an open case
)

// Reason is one line of an explanation. P is the score points (graph) or
// the limit that was exceeded (naive).
type Reason struct {
	Code string `json:"c"`
	N    int    `json:"n"`
	P    int    `json:"p"`
}

// Decision is what a side answers to an action.
type Decision struct {
	Act   Act
	Score int
	Why   []Reason
	Links Links
}

type outcome struct {
	refused bool // the purchase did not happen
	paid    int  // benefit paid now
	held    int  // benefit on hold
	denied  int  // benefit not paid
	sms     int  // 0 none, 1 passed, 2 failed
}

// Metrics of one side. Money in ₸.
type Metrics struct {
	Saved         int `json:"saved"`   // abusive benefits not paid
	Leaked        int `json:"leaked"`  // abusive benefits paid
	Held          int `json:"held"`    // abusive benefits on hold now
	HonestDenied  int `json:"hden"`    // benefits honest people did not get
	FalseBlocks   int `json:"fb"`      // honest accounts denied / reviewed / blocked
	Friction      int `json:"fr"`      // honest accounts with an extra check or worse
	Active        int `json:"active"`  // honest accounts that did anything
	Shared        int `json:"shared"`  // ... of them in families, offices, mobile operator
	SharedBlocked int `json:"shb"`     // ... of those hit by a hard decision
	Refused       int `json:"rf"`      // honest purchases refused
	RefusedValue  int `json:"rfv"`     // ... their amount
	Caught        int `json:"caught"`  // attacks with at least half of the stake stopped
	Attacks       int `json:"attacks"` // attacks launched
	Decided       int `json:"n"`       // decisions on benefits
}

// per-account flags
const (
	fActive = 1 << iota
	fHard0  // hard decision applied
	fHard1  // hard decision decided
	fFric0
	fFric1
)

type accState struct {
	newcAt int    // newcomer discount paid (applied), or never
	refs   []int  // referral bonuses paid or held (applied)
	hardAt [2]int // last hard decision: [applied, decided]
	caseAt int    // last review (applied)
	flags  uint8
	worst  Act
}

type hold struct {
	acc, value, created, due int
	mask                     int // which metric sets it books into (1 applied, 2 decided)
	camp                     *Campaign
	abuse                    bool
}

// Side is one decision implementation with its own state and counters.
type Side struct {
	mode  Mode
	st    []accState
	holds []hold
	rng   *rand.Rand
	m     [2]Metrics // [applied, decided]; equal unless quiet mode was on
	ev    []Event
	last  []Decision // last decision per account (for inspect)
}

func newSide(m Mode, seed uint64) *Side {
	return &Side{mode: m, rng: rand.New(rand.NewPCG(seed, 10+uint64(m)))}
}

func (s *Side) state(id int) *accState {
	i := id - FirstAccount
	for len(s.st) <= i {
		s.st = append(s.st, accState{newcAt: never, hardAt: [2]int{never, never}, caseAt: never})
		s.last = append(s.last, Decision{})
	}
	return &s.st[i]
}

// Metrics returns the applied (k=0) or decided (k=1) counters.
func (s *Side) Metrics(k int) Metrics { return s.m[k] }

// ── naive ─────────────────────────────────────────────────────────────────

func (s *Side) naive(w *World, a Action, acc *Account) Decision {
	var d Decision
	if ip := w.MaxOn(acc, Network); ip > w.cfg.NaiveIP {
		d.Why = append(d.Why, Reason{"ip", ip, w.cfg.NaiveIP})
	}
	if dev := w.MaxOn(acc, Device); dev > w.cfg.NaiveDev {
		d.Why = append(d.Why, Reason{"dev", dev, w.cfg.NaiveDev})
	}
	if len(d.Why) > 0 {
		d.Act = Block
	}
	return d
}

// ── graph ─────────────────────────────────────────────────────────────────

func (s *Side) graph(w *World, a Action, acc *Account) Decision {
	var d Decision
	if a.Kind == Buy {
		return d // a purchase without a benefit is never scored
	}
	now := w.now
	cl := w.Cluster(acc.ID)
	var tries1h, newc30, young, fails, refs24 int
	lastNewc := never
	caseOpen := false
	for _, b := range cl {
		bs, ba := s.state(b), w.Acc(b)
		if b != acc.ID {
			t := max(bs.newcAt, ba.HistNew)
			if t > now-30*Day {
				newc30++
			}
			lastNewc = max(lastNewc, t)
			if recentCount(ba.tries, now, Hour) > 0 {
				tries1h++
			}
			if ba.Created > now-Hour {
				young++
			}
		}
		fails += recentCount(ba.fails, now, 30)
		refs24 += recentCount(bs.refs, now, Day)
		if bs.caseAt > now-Day {
			caseOpen = true
		}
	}
	if a.Kind == Promo && !a.Valid {
		fails-- // the attempt being decided is already recorded
	}
	add := func(code string, n, p int) {
		d.Why = append(d.Why, Reason{code, n, p})
		d.Score += p
	}
	kinds := w.SharedKinds(acc)
	switch a.Kind {
	case Newcomer:
		if now-acc.Created < Day && newc30 > 0 {
			add("newc30", newc30, PtsNewc30)
		}
		if tries1h > 0 {
			add("newc1h", tries1h, min(CapNewc1h, PtsNewc1h*tries1h))
		}
		if young >= 3 {
			add("young", young, PtsYoung)
		}
		if popcount(kinds) >= 2 && len(cl) > 1 {
			add("multi", kinds, PtsMulti) // N is the mask: 1<<Device | 1<<Card | 1<<Phone
		}
	case Promo:
		if fails >= 3 {
			add("fails", fails, min(CapFails, PtsFails*fails))
		}
	case Referral:
		if a.Inviter != 0 && w.Linked(acc.ID, a.Inviter) {
			add("selfref", 0, PtsSelfRef)
			if kinds&(1<<Card|1<<Phone) != 0 {
				add("refpay", 0, PtsRefPay)
			}
		}
		if refs24 > 0 {
			add("ref24", refs24, min(CapRef24, PtsRef24*refs24))
		}
		if young >= 3 {
			add("young", young, PtsYoung)
		}
	}
	if caseOpen && d.Score > 0 {
		add("case", 0, PtsCaseOpen)
	}
	if a.Kind == Newcomer && newc30 == 0 && lastNewc > never {
		add("newc_old", (now-lastNewc)/Day, 0) // explained, not scored
	}
	if a.Kind != Promo {
		if n := w.SameNetwork(acc); n >= 5 {
			p := 0 // a weak signal never decides alone
			if d.Score > 0 {
				p = PtsWeak
			}
			add("weak", n, p)
		}
	}
	d.Score = min(100, d.Score)
	d.Act = ladder(a.Kind, d.Score)
	d.Links = w.ClusterLinks(acc.ID)
	return d
}

func ladder(k ActKind, score int) Act {
	switch {
	case score >= ScoreReview:
		return Review
	case score >= ScoreDeny:
		return Deny
	case score >= ScoreSoft:
		if k == Referral {
			return Hold // an SMS proves nothing about inviting yourself
		}
		return Step
	}
	return Allow
}

func popcount(x int) int {
	n := 0
	for ; x != 0; x &= x - 1 {
		n++
	}
	return n
}

// ── applying decisions ───────────────────────────────────────────────────

func (s *Side) resolve(a Action, d Decision, abuse bool) outcome {
	var o outcome
	v := a.Value
	switch d.Act {
	case Allow:
		o.paid = v
	case Hold:
		o.held = v
	case Step:
		p := SMSPassHonest
		if abuse {
			p = SMSPassAbuse
		}
		if s.rng.Float64() < p {
			o.sms, o.paid = 1, v
		} else {
			o.sms, o.denied = 2, v
		}
	case Deny, Review:
		o.denied = v
	case Block:
		o.refused, o.denied = true, v
	}
	return o
}

// Handle decides on one action. In quiet mode the decision is recorded and
// counted as "would", but the action goes through as if allowed.
func (s *Side) Handle(w *World, a Action, quiet bool) {
	acc := w.Acc(a.Acc)
	st := s.state(a.Acc)
	if !acc.Abuse && st.flags&fActive == 0 {
		st.flags |= fActive
		for k := range s.m {
			s.m[k].Active++
			if acc.Shared {
				s.m[k].Shared++
			}
		}
	}
	var d Decision
	if s.mode == Naive {
		d = s.naive(w, a, acc)
	} else {
		d = s.graph(w, a, acc)
	}
	s.last[a.Acc-FirstAccount] = d
	dec := s.resolve(a, d, acc.Abuse)
	if quiet {
		s.book(w, 1, a, acc, Allow, outcome{paid: a.Value})
		s.book(w, 2, a, acc, d.Act, dec)
		s.effects(w, a, Allow, outcome{paid: a.Value}, 1)
		s.effects(w, a, d.Act, dec, 2)
	} else {
		s.book(w, 3, a, acc, d.Act, dec)
		s.effects(w, a, d.Act, dec, 3)
	}
	repeat := d.Act == Block && st.worst == Block
	if d.Act > st.worst {
		st.worst = d.Act
	}
	s.emitDecision(w, a, acc, d, dec, quiet, repeat)
}

// effects updates the state the graph scores from (applied part only) and
// the hard-decision marks; mask: 1 applied, 2 decided.
func (s *Side) effects(w *World, a Action, act Act, o outcome, mask int) {
	st := s.state(a.Acc)
	if mask&1 != 0 {
		if a.Kind == Newcomer && o.paid > 0 {
			st.newcAt = w.now
		}
		if a.Kind == Referral && (o.paid > 0 || o.held > 0) {
			st.refs = append(st.refs, w.now)
		}
		if act == Review {
			st.caseAt = w.now
		}
	}
	for k := 0; k < 2; k++ {
		if mask&(1<<k) != 0 && act.Hard() {
			st.hardAt[k] = w.now
		}
	}
	if o.held > 0 {
		s.holds = append(s.holds, hold{acc: a.Acc, value: o.held, created: w.now, due: w.now + HoldTicks, mask: mask, camp: a.Camp, abuse: w.Acc(a.Acc).Abuse})
	}
}

// book adds an outcome to the metric sets in mask.
func (s *Side) book(w *World, mask int, a Action, acc *Account, act Act, o outcome) {
	st := s.state(a.Acc)
	for k := 0; k < 2; k++ {
		if mask&(1<<k) == 0 {
			continue
		}
		m := &s.m[k]
		if a.Kind != Buy && a.Value > 0 {
			m.Decided++
		}
		if acc.Abuse {
			m.Saved += o.denied
			m.Leaked += o.paid
			m.Held += o.held
			if a.Camp != nil {
				cs := &a.Camp.Stats[s.mode][k]
				cs.Stake += a.Value
				cs.Saved += o.denied
				cs.Leaked += o.paid
				cs.Held += o.held
			}
			continue
		}
		m.HonestDenied += o.denied
		if o.refused {
			m.Refused++
			m.RefusedValue += a.Price
		}
		s.markHonest(m, st, acc, k, act.Hard(), act >= Step)
	}
}

func (s *Side) markHonest(m *Metrics, st *accState, acc *Account, k int, hard, fric bool) {
	hb, fb := uint8(fHard0<<k), uint8(fFric0<<k)
	if hard && st.flags&hb == 0 {
		st.flags |= hb
		m.FalseBlocks++
		if acc.Shared {
			m.SharedBlocked++
		}
	}
	if (fric || hard) && st.flags&fb == 0 {
		st.flags |= fb
		m.Friction++
	}
}

// Tick pays or cancels holds that are due.
func (s *Side) Tick(w *World) {
	keep := s.holds[:0]
	var due []hold
	for _, h := range s.holds {
		if h.due <= w.now {
			due = append(due, h)
		} else {
			keep = append(keep, h)
		}
	}
	s.holds = keep
	for _, h := range due {
		for k := 0; k < 2; k++ {
			if h.mask&(1<<k) == 0 {
				continue
			}
			cancel := false
			for _, b := range w.Cluster(h.acc) {
				if s.state(b).hardAt[k] >= h.created {
					cancel = true
					break
				}
			}
			m := &s.m[k]
			acc := w.Acc(h.acc)
			if h.abuse {
				m.Held -= h.value
				if cancel {
					m.Saved += h.value
				} else {
					m.Leaked += h.value
				}
				if h.camp != nil {
					cs := &h.camp.Stats[s.mode][k]
					cs.Held -= h.value
					if cancel {
						cs.Saved += h.value
					} else {
						cs.Leaked += h.value
					}
				}
			} else if cancel {
				m.HonestDenied += h.value
				s.markHonest(m, s.state(h.acc), acc, k, true, true)
			}
			// one journal line per hold, from the set the page shows
			if k == 1 || h.mask == 1 {
				s.emitHold(w, h, cancel, h.mask == 2)
			}
		}
	}
}

// Finish closes all holds as if their time had come (tests use it before
// checking totals).
func (s *Side) Finish(w *World) {
	for i := range s.holds {
		s.holds[i].due = w.now
	}
	s.Tick(w)
}
