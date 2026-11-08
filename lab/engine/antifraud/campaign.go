package antifraud

import (
	"errors"
	"math/rand/v2"
)

// CampKind is a scripted scenario the user launches with a button: four
// attacks and three honest situations that look like attacks.
type CampKind uint8

const (
	CFarm   CampKind = iota // account farm: many new accounts take the newcomer discount
	CPromo                  // promo code brute force
	CRing                   // referral ring: one person invites themselves
	CRereg                  // re-registration for the newcomer discount
	CFamily                 // honest: a new family member registers on the home tablet
	COffice                 // honest: colleagues order with the corporate card and code
	CFamRef                 // honest: a parent invites a child on the home tablet
	numCamps
)

var campNames = [numCamps]string{"farm", "promo", "ring", "rereg", "family", "office", "famref"}

func (k CampKind) String() string { return campNames[k] }

// Abuse reports whether the campaign is an attack.
func (k CampKind) Abuse() bool { return k <= CRereg }

// ParseCamp maps a name to a campaign kind.
func ParseCamp(s string) (CampKind, bool) {
	for i, n := range campNames {
		if n == s {
			return CampKind(i), true
		}
	}
	return 0, false
}

// CampStats is the money of one campaign as seen by one side.
type CampStats struct {
	Stake  int `json:"stake"`  // abusive benefits asked for, ₸
	Saved  int `json:"saved"`  // ... not paid
	Leaked int `json:"leaked"` // ... paid
	Held   int `json:"held"`   // ... on hold right now
}

// Campaign is a launched scenario.
type Campaign struct {
	ID    int
	Kind  CampKind
	Group int
	Start int
	End   int // last scheduled tick
	accs  []int
	// Stats per side (Naive, Graph) × (applied, decided). They differ only in
	// quiet mode, where decisions are recorded but not applied.
	Stats [2][2]CampStats
}

// On reports whether the campaign still has steps to run.
func (c *Campaign) On(now int) bool { return now <= c.End }

func (c *Campaign) local(i int) int {
	if i < 0 || i >= len(c.accs) {
		return 0
	}
	return c.accs[i]
}

func (c *Campaign) setLocal(i, id int) {
	for len(c.accs) <= i {
		c.accs = append(c.accs, 0)
	}
	c.accs[i] = id
}

func (c *Campaign) update(*World) {}

// Accounts returns the campaign's accounts created so far.
func (c *Campaign) Accounts() []int {
	var out []int
	for _, id := range c.accs {
		if id != 0 {
			out = append(out, id)
		}
	}
	return out
}

// MaxActive bounds concurrent campaigns of one kind.
const MaxActive = 3

// ErrBusy: too many campaigns of this kind are running, or the world is full.
var ErrBusy = errors.New("antifraud: too many running campaigns or the world is full")

// Launch starts a campaign now. Each campaign has its own RNG stream, so
// launching one does not change the honest background.
func (w *World) Launch(k CampKind) (*Campaign, error) {
	active := 0
	for _, c := range w.camps {
		if c.Kind == k && c.On(w.now) {
			active++
		}
	}
	if active >= MaxActive || len(w.accs)+20 > MaxAccounts || k >= numCamps {
		return nil, ErrBusy
	}
	c := &Campaign{ID: len(w.camps) + 1, Kind: k, Start: w.now}
	r := rand.New(rand.NewPCG(w.cfg.Seed, 1000+uint64(c.ID)))
	b := builder{w: w, c: c, r: r}
	switch k {
	case CFarm:
		b.farm()
	case CPromo:
		b.promo()
	case CRing:
		b.ring()
	case CRereg:
		b.rereg()
	case CFamily:
		b.family()
	case COffice:
		b.office()
	case CFamRef:
		b.famref()
	}
	if b.n == 0 {
		return nil, ErrNoFamily
	}
	w.camps = append(w.camps, c)
	return c, nil
}

// ErrNoFamily: every family got a new member recently.
var ErrNoFamily = errors.New("antifraud: every family grew recently")

type builder struct {
	w *World
	c *Campaign
	r *rand.Rand
	n int // next local index
}

func (b *builder) group(k GroupKind) *Group {
	g := b.w.newGroup(k)
	b.c.Group = g.ID
	return g
}

// signup schedules a new account; returns its local index.
func (b *builder) signup(at, group int, ids []int, created, histNew int) int {
	i := b.n
	b.n++
	b.w.schedule(item{at: at, op: opSignup, camp: b.c, local: i, group: group, ids: ids, created: created, histNew: histNew})
	b.end(at)
	return i
}

// existing creates an account that was already there (backdated) right now.
func (b *builder) existing(group int, ids []int, ageMin, ageMax int) int {
	created := b.w.now - (ageMin*Day + b.r.IntN((ageMax-ageMin+1)*Day))
	a := b.w.signup(group, ids, created, created+5+b.r.IntN(40))
	i := b.n
	b.n++
	b.c.setLocal(i, a.ID)
	return i
}

func (b *builder) act(at, local int, k ActKind, val int, ok bool, inv int) {
	b.w.schedule(item{at: at, op: opAct, camp: b.c, local: local, act: k, val: val, ok: ok, inv: inv, price: price(b.r)})
	b.end(at)
}

func (b *builder) end(at int) {
	if at > b.c.End {
		b.c.End = at
	}
}

// FarmPerDevice: a farm runs this many accounts per device (phone or
// emulator profile) — about what families have on a shared tablet.
const FarmPerDevice = 3

// farm: 12–16 new accounts over ~20 minutes, three per device, one fresh
// mobile-proxy IP each, paid with two cards. Every account takes the
// newcomer discount.
func (b *builder) farm() {
	g := b.group(GFarm)
	w, r := b.w, b.r
	n := 12 + r.IntN(5)
	devs := w.newIdents(Device, (n+FarmPerDevice-1)/FarmPerDevice)
	cards := w.newIdents(Card, 2)
	proxies := w.newIdents(Network, 3*n)
	at := w.now + 1
	for i := 0; i < n; i++ {
		ids := []int{devs[i%len(devs)], cards[r.IntN(2)], w.newIdent(Phone), proxies[r.IntN(len(proxies))]}
		l := b.signup(at, g.ID, ids, at, never)
		b.act(at+1+r.IntN(3), l, Newcomer, NewcomerValue, false, -1)
		at += 1 + r.IntN(2)
	}
}

// promo: three accounts on one laptop behind rotating proxies try ~40 codes
// in 20 minutes; a few of them happen to exist.
func (b *builder) promo() {
	g := b.group(GPromo)
	w, r := b.w, b.r
	dev := w.newIdent(Device)
	proxies := w.newIdents(Network, 20)
	var acc [3]int
	for i := range acc {
		acc[i] = b.signup(w.now+1+i, g.ID, []int{dev, w.newIdent(Phone), proxies[r.IntN(len(proxies))]}, w.now+1+i, never)
	}
	tries := 36 + r.IntN(10)
	hitAt := tries/2 + r.IntN(tries/2) // at least one code is found, late enough to be visible
	at := w.now + 4
	for i := 0; i < tries; i++ {
		ok := i == hitAt || r.Float64() < 0.07
		val := 0
		if ok {
			val = PromoValue
		}
		b.act(at, acc[i%3], Promo, val, ok, -1)
		if i%2 == 1 {
			at++
		}
	}
}

// ring: an established account invites 5–7 "friends" that are the same
// person: the same phone or laptop, mostly the same card and home Wi-Fi.
// Each friend makes a first order, which pays the referral bonus.
func (b *builder) ring() {
	g := b.group(GRing)
	w, r := b.w, b.r
	d1, d2 := w.newIdent(Device), w.newIdent(Device)
	c1, c2 := w.newIdent(Card), w.newIdent(Card)
	home := w.newIdent(Network)
	main := b.existing(g.ID, []int{d1, c1, w.newIdent(Phone), home}, 30, 300)
	k := 5 + r.IntN(3)
	at := w.now
	prev := main
	for i := 0; i < k; i++ {
		at += 3 + r.IntN(5)
		dev, card, net := d1, c1, home
		if i%2 == 1 {
			dev = d2
		}
		if r.Float64() < 0.2 {
			card = c2
		}
		if r.Float64() < 0.4 {
			net = w.newIdent(Network) // mobile data
		}
		l := b.signup(at, g.ID, []int{dev, card, w.newIdent(Phone), net}, at, never)
		inv := main
		if r.IntN(2) == 0 {
			inv = prev
		}
		b.act(at+2+r.IntN(4), l, Referral, ReferralValue, false, inv)
		prev = l
	}
}

// rereg: someone who used the newcomer discount a few days ago registers
// again three times — same phone handset and card, a new virtual number.
func (b *builder) rereg() {
	g := b.group(GRereg)
	w, r := b.w, b.r
	dev, card, home := w.newIdent(Device), w.newIdent(Card), w.newIdent(Network)
	b.existing(g.ID, []int{dev, card, w.newIdent(Phone), home}, 2, 10)
	at := w.now + 2
	for i := 0; i < 3; i++ {
		l := b.signup(at, g.ID, []int{dev, card, w.newIdent(Phone), home}, at, never)
		b.act(at+1+r.IntN(2), l, Newcomer, NewcomerValue, false, -1)
		at += 8 + r.IntN(6)
	}
}

// families returns the family groups in creation order.
func (w *World) families() []*Group {
	var out []*Group
	for _, g := range w.groups {
		if g.Kind == GFamily {
			out = append(out, g)
		}
	}
	return out
}

// freeFamilies counts families that have not grown in the last few days.
func (w *World) freeFamilies() int {
	n := 0
	for _, g := range w.families() {
		if g.grown < w.now-3*Day {
			n++
		}
	}
	return n
}

// nthFamily picks the family for an honest family scenario: the first one
// that has not grown in the last few days, so repeated presses walk through
// all families (the third one joined recently). nil when every family grew
// recently — a family does not add three members in an hour.
func (b *builder) nthFamily() *Group {
	for _, g := range b.w.families() {
		if g.grown < b.w.now-3*Day {
			g.grown = b.w.now
			return g
		}
	}
	return nil
}

// family: a teenager registers on the home tablet, pays with a parent's card
// (or their own) and takes the newcomer discount — honest, but it looks like
// re-registration.
func (b *builder) family() {
	w, r := b.w, b.r
	g := b.nthFamily()
	if g == nil {
		return
	}
	b.c.Group = g.ID
	card := g.Card
	if r.IntN(3) == 0 {
		card = w.newIdent(Card)
	}
	at := w.now + 1
	l := b.signup(at, g.ID, []int{g.Dev, card, w.newIdent(Phone), g.Net}, at, never)
	b.act(at+2, l, Newcomer, NewcomerValue, false, -1)
}

// famref: a parent invites a child, who registers on the home tablet and
// makes a first order. A real referral between two real people.
func (b *builder) famref() {
	w := b.w
	g := b.nthFamily()
	if g == nil {
		return
	}
	b.c.Group = g.ID
	inv := 0
	for _, id := range g.Members {
		if w.hasIdent(w.Acc(id), g.Dev) {
			inv = id
			break
		}
	}
	b.c.setLocal(0, inv)
	b.n = 1
	at := w.now + 1
	l := b.signup(at, g.ID, []int{g.Dev, w.newIdent(Card), w.newIdent(Phone), g.Net}, at, never)
	b.act(at+3, l, Referral, ReferralValue, false, 0)
}

// office: four colleagues order within minutes, three of them with the
// corporate card, all with the company's promo code.
func (b *builder) office() {
	w := b.w
	var g *Group
	for _, x := range w.groups {
		if x.Kind == GOffice {
			g = x
			break
		}
	}
	if g == nil {
		return
	}
	b.c.Group = g.ID
	for i := 0; i < 4 && i < len(g.Members); i++ {
		b.c.setLocal(i, g.Members[i])
		b.n = i + 1
		b.act(w.now+1+i, i, Promo, PromoValue, true, -1)
	}
}

func (w *World) hasIdent(a *Account, x int) bool {
	for _, have := range a.IDs {
		if have == x {
			return true
		}
	}
	return false
}
