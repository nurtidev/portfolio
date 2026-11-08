package antifraud

// Event is one line of the decision feed. Language-neutral: the page turns
// it into a sentence (templates in lab/antifraud/i18n.js).
type Event struct {
	T   int      `json:"t"`             // tick
	K   string   `json:"k"`             // newc | promo | ref | buy | hold_paid | hold_cancel | camp
	L   string   `json:"l"`             // trace | info | warn | bad | good
	A   int      `json:"a,omitempty"`   // account
	G   int      `json:"g,omitempty"`   // its ground-truth group
	Inv int      `json:"inv,omitempty"` // referral: inviter
	Act string   `json:"act,omitempty"` // allow | hold | sms | deny | review | block
	S   int      `json:"s,omitempty"`   // graph score
	V   int      `json:"v,omitempty"`   // benefit at stake, ₸
	SMS int      `json:"sms,omitempty"` // 1 passed, 2 failed
	Rf  bool     `json:"rf,omitempty"`  // purchase refused
	Q   bool     `json:"q,omitempty"`   // quiet mode: decided, not applied
	X   bool     `json:"x,omitempty"`   // ground truth: the account is an attacker
	C   int      `json:"c,omitempty"`   // campaign id
	CK  string   `json:"ck,omitempty"`  // camp: campaign kind
	Ln  *Links   `json:"ln,omitempty"`  // cluster summary
	R   []Reason `json:"r,omitempty"`   // reasons with points (graph) or limits (naive)
}

// Event levels: what the outcome means, judged by ground truth.
const (
	lvTrace = "trace" // routine, hidden by default
	lvInfo  = "info"  // held, flagged
	lvWarn  = "warn"  // an honest person got an extra check
	lvBad   = "bad"   // an honest person was hurt, or an attacker got paid
	lvGood  = "good"  // an attacker did not get paid
)

const maxPendingEvents = 800

func (s *Side) emit(e Event) {
	if len(s.ev) >= maxPendingEvents {
		dropped := false
		for i := range s.ev {
			if s.ev[i].L == lvTrace {
				s.ev = append(s.ev[:i], s.ev[i+1:]...)
				dropped = true
				break
			}
		}
		if !dropped {
			s.ev = s.ev[1:]
		}
	}
	s.ev = append(s.ev, e)
}

// TakeEvents drains the feed.
func (s *Side) TakeEvents() []Event {
	ev := s.ev
	s.ev = nil
	return ev
}

func levelOf(abuse bool, act Act, o outcome) string {
	if abuse {
		switch {
		case o.denied > 0 || o.refused:
			return lvGood
		case o.held > 0:
			return lvInfo
		case o.paid > 0:
			return lvBad
		}
		return lvTrace // no money at stake: a wrong code is routine, however many
	}
	switch {
	case act.Hard():
		return lvBad
	case act == Step:
		return lvWarn
	case act == Hold:
		return lvInfo
	}
	return lvTrace
}

func (s *Side) emitDecision(w *World, a Action, acc *Account, d Decision, o outcome, quiet, repeat bool) {
	if a.Kind == Buy && d.Act == Allow {
		return
	}
	e := Event{
		T: w.now, K: a.Kind.String(), A: a.Acc, G: acc.Group, Inv: a.Inviter, Act: d.Act.String(),
		S: d.Score, V: a.Value, SMS: o.sms, Rf: o.refused, Q: quiet && d.Act != Allow, X: acc.Abuse, R: d.Why,
		L: levelOf(acc.Abuse, d.Act, o),
	}
	if a.Camp != nil {
		e.C = a.Camp.ID
	}
	if d.Links.N > 0 {
		ln := d.Links
		e.Ln = &ln
	}
	if a.Camp != nil && !acc.Abuse && e.L == lvTrace {
		e.L = lvGood // an honest scenario the user launched went through untouched
	}
	if repeat && e.L != lvGood {
		e.L = lvTrace // the same account refused again: counted, not repeated in the feed
	}
	s.emit(e)
}

func (s *Side) emitHold(w *World, h hold, cancel, quiet bool) {
	e := Event{T: w.now, K: "hold_paid", A: h.acc, G: w.Acc(h.acc).Group, V: h.value, X: h.abuse, Q: quiet}
	if cancel {
		e.K = "hold_cancel"
	}
	if h.camp != nil {
		e.C = h.camp.ID
	}
	switch {
	case h.abuse && cancel, !h.abuse && !cancel:
		e.L = lvGood
	default:
		e.L = lvBad
	}
	s.emit(e)
}
