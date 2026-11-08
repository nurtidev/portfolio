// Package antifraud models promo abuse on a consumer platform (tickets,
// marketplace, delivery — anything with a newcomer discount, promo codes and
// "invite a friend") and compares two ways to stop it on the same stream of
// events:
//
//	Naive: block an account when too many accounts sit on one IP or one device.
//	Graph: link accounts through shared identifiers (device, card, phone,
//	network) with weights, cluster them, score each benefit by what the
//	cluster has been doing, and answer on a ladder: allow → hold the payout →
//	step-up check (SMS) → deny the discount but not the purchase → review.
//
// The world is synthetic and honest about the hard part: families share a
// tablet and a card, offices and mobile operators put dozens of people behind
// one IP. Those look like "multi-accounts" and must not be cut. Attacks are
// launched by the user: an account farm, promo code brute force, a referral
// ring, re-registration for the newcomer discount.
//
// Ground truth (who is honest, which campaign an account belongs to) lives in
// the world and is never read by either decision side; it is only used to
// count saved budget, leaks and false blocks. One tick is one minute of model
// time; everything is deterministic for a given seed and command sequence.
package antifraud

import "math/rand/v2"

// Time, in ticks (one tick = one minute of model time).
const (
	TickMin = 1
	Hour    = 60
	Day     = 24 * Hour
)

// never is a tick long before any history.
const never = -1 << 40

// Kind is the type of an identifier an account is seen with.
type Kind uint8

const (
	Device  Kind = iota // device fingerprint
	Card                // payment card (hashed)
	Phone               // phone number
	Network             // public IP / Wi-Fi / NAT
	numKinds
)

var kindNames = [numKinds]string{"dev", "card", "phone", "net"}

func (k Kind) String() string { return kindNames[k] }

// Weight is how much sharing one identifier of this kind says about two
// accounts being the same person. A shared phone or card is strong evidence;
// a shared device a bit less (families share tablets); a shared network is
// weak (home Wi-Fi, office NAT, a mobile operator puts thousands behind one IP).
var Weight = [numKinds]float64{Device: 0.6, Card: 0.9, Phone: 1.0, Network: 0.15}

// LinkThreshold: two accounts are linked when the weights of the identifiers
// they share add up to at least this. A network alone never links.
const LinkThreshold = 0.5

// GroupKind is the ground truth about a set of accounts.
type GroupKind uint8

const (
	GSolo   GroupKind = iota // honest, nothing shared
	GMobile                  // honest, same mobile operator IP (CGNAT)
	GFamily                  // honest: home Wi-Fi, shared tablet, a parent's card
	GOffice                  // honest: office NAT, a corporate card
	GFarm                    // attack: account farm
	GPromo                   // attack: promo code brute force
	GRing                    // attack: referral ring
	GRereg                   // attack: re-registration for the newcomer discount
)

var groupNames = [...]string{"solo", "mobile", "family", "office", "farm", "promo", "ring", "rereg"}

func (k GroupKind) String() string { return groupNames[k] }

// Abuse reports whether accounts of this group are attackers.
func (k GroupKind) Abuse() bool { return k >= GFarm }

// SharedHonest: honest people who share identifiers with others — the ones
// naive rules hurt.
func (k GroupKind) SharedHonest() bool { return k == GMobile || k == GFamily || k == GOffice }

// Money, in tenge.
const (
	NewcomerValue = 3000 // discount on the first order
	PromoValue    = 2000 // a promo code
	ReferralValue = 3000 // 1 500 to the inviter + 1 500 to the friend
)

// ActKind is what an account does that the antifraud system decides on.
type ActKind uint8

const (
	Buy      ActKind = iota // plain purchase, no benefit
	Newcomer                // first purchase with the newcomer discount
	Promo                   // purchase with a promo code (valid or not)
	Referral                // friend's first purchase: referral bonus
)

var actNames = [...]string{"buy", "newc", "promo", "ref"}

func (k ActKind) String() string { return actNames[k] }

// Action is one event to decide on.
type Action struct {
	Kind    ActKind
	Acc     int
	Value   int  // benefit at stake, ₸ (0 for a plain buy or an invalid code)
	Price   int  // order amount, ₸
	Valid   bool // promo: the code exists
	Inviter int  // referral: who invited
	Camp    *Campaign
}

// Account is one user account.
type Account struct {
	ID      int
	Group   int
	Created int
	Abuse   bool
	Shared  bool  // member of a family / office / mobile group (ground truth)
	IDs     []int // identifier ids
	HistNew int   // tick the newcomer discount was used before the sim (or never)
	fails   []int // ticks of invalid promo attempts (world fact)
	tries   []int // ticks of newcomer-discount requests (world fact, granted or not)
}

// Ident is a device, card, phone or network.
type Ident struct {
	ID   int
	Kind Kind
	Accs []int // account ids, in attach order
	pub  bool  // already sent to the page
}

// Group is a ground-truth set of accounts (a family, an office, a campaign).
type Group struct {
	ID      int
	Kind    GroupKind
	Idx     int // 1-based number within its kind, for labels
	Members []int
	// shared identifiers of honest groups (0 = none)
	Net, Dev, Card int
	Recent         bool // family joined the platform within the last month
	grown          int  // last tick a new member joined (background)
}

// FirstAccount is the id of the first account (ids look like order numbers).
const FirstAccount = 1001

// Config sets up a world. Population sizes are knobs for tests; the page
// uses the defaults.
type Config struct {
	Seed     uint64
	View     string // "naive" | "graph"
	Quiet    bool
	Solos    int
	Mobile   float64 // share of solo users behind the mobile operator IP
	Families []int   // sizes
	Offices  []int   // sizes
	NaiveIP  int     // naive: block when more accounts than this on one network
	NaiveDev int     // naive: ... or on one device
	// background rates per tick
	BuyRate, PromoRate, SignupRate, ReferRate, EdgeRate float64
	MaxSignups                                          int
}

// DefaultConfig is the world on the page.
func DefaultConfig() Config {
	return Config{
		Seed: 42, View: "graph",
		Solos: 26, Mobile: 0.5,
		Families: []int{3, 4, 3, 4},
		Offices:  []int{9, 7},
		NaiveIP:  5, NaiveDev: 3,
		BuyRate: 0.3, PromoRate: 0.05, SignupRate: 0.02, ReferRate: 0.006, EdgeRate: 0.006,
		MaxSignups: 60,
	}
}

func (c *Config) normalize() {
	d := DefaultConfig()
	if c.View != "naive" && c.View != "graph" {
		c.View = d.View
	}
	if c.NaiveIP < 1 {
		c.NaiveIP = d.NaiveIP
	}
	if c.NaiveDev < 1 {
		c.NaiveDev = d.NaiveDev
	}
	if c.Solos < 0 {
		c.Solos = 0
	}
	if c.Solos > 200 {
		c.Solos = 200
	}
}

// MaxAccounts bounds the world (the page draws every account).
const MaxAccounts = 520

type opKind uint8

const (
	opSignup opKind = iota
	opAct
)

// item is something scheduled for a tick: an account signs up or acts.
// Campaign items address accounts by campaign-local index, filled at signup.
type item struct {
	at    int
	op    opKind
	camp  *Campaign
	local int // campaign-local account index (camp != nil)
	acc   int // account id (camp == nil)
	inv   int // referral inviter: local index if >= 0 and camp != nil
	invID int // referral inviter: account id otherwise
	// signup
	group   int
	ids     []int
	created int // signup: creation tick (backdated for existing accounts)
	histNew int
	// act
	act   ActKind
	val   int
	ok    bool // promo: valid code
	price int  // order amount, ₸
}

// World is the population, its identifiers, the link graph and the schedule.
type World struct {
	cfg     Config
	now     int
	accs    []*Account
	ids     []*Ident
	groups  []*Group
	camps   []*Campaign
	queue   []item
	honest  []int // honest account ids active in the background
	rng     *rand.Rand
	signups int
	mobile  int // the mobile operator network ident

	// union-find over account index (id - FirstAccount)
	parent  []int
	members [][]int // per root: account ids

	stamp  []int // scratch marks per ident index (see graph.go)
	astamp []int // scratch marks per account index
	stampN int

	// additions not yet sent to the page
	addG []int // group ids
	addA []int // account ids
	addX []int // ident ids
	addE [][2]int
	full bool // the next frame must tell the page to start over
}

// Acc returns the account with id.
func (w *World) Acc(id int) *Account { return w.accs[id-FirstAccount] }

// Ident returns the identifier with id.
func (w *World) Ident(id int) *Ident { return w.ids[id-1] }

func (w *World) newIdent(k Kind) int {
	id := len(w.ids) + 1
	w.ids = append(w.ids, &Ident{ID: id, Kind: k})
	w.stamp = append(w.stamp, 0)
	return id
}

func (w *World) newIdents(k Kind, n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = w.newIdent(k)
	}
	return out
}

func (w *World) newGroup(k GroupKind) *Group {
	idx := 1
	for _, g := range w.groups {
		if g.Kind == k {
			idx++
		}
	}
	g := &Group{ID: len(w.groups) + 1, Kind: k, Idx: idx, grown: never}
	w.groups = append(w.groups, g)
	w.addG = append(w.addG, g.ID)
	return g
}

// Group returns the group with id.
func (w *World) Group(id int) *Group { return w.groups[id-1] }

// signup creates an account, attaches its identifiers and links it.
func (w *World) signup(group int, ids []int, created, histNew int) *Account {
	g := w.Group(group)
	a := &Account{
		ID: FirstAccount + len(w.accs), Group: group, Created: created,
		Abuse: g.Kind.Abuse(), Shared: g.Kind.SharedHonest(), HistNew: histNew,
	}
	w.accs = append(w.accs, a)
	w.parent = append(w.parent, len(w.parent))
	w.members = append(w.members, []int{a.ID})
	g.Members = append(g.Members, a.ID)
	w.addA = append(w.addA, a.ID)
	for _, x := range ids {
		w.attach(a, x)
	}
	w.link(a)
	if !a.Abuse {
		w.honest = append(w.honest, a.ID)
	}
	return a
}

func (w *World) attach(a *Account, x int) {
	for _, have := range a.IDs {
		if have == x {
			return
		}
	}
	id := w.Ident(x)
	a.IDs = append(a.IDs, x)
	id.Accs = append(id.Accs, a.ID)
	if !id.pub {
		id.pub = true
		w.addX = append(w.addX, x)
	}
	w.addE = append(w.addE, [2]int{a.ID, x})
}

// NewWorld builds the honest population: solo users (half of them behind the
// mobile operator IP), families and offices, all with months of history.
func NewWorld(cfg Config) *World {
	cfg.normalize()
	w := &World{cfg: cfg, rng: rand.New(rand.NewPCG(cfg.Seed, 1)), full: true}
	r := w.rng
	w.mobile = w.newIdent(Network)
	past := func(minDays, maxDays int) int { return -(minDays*Day + r.IntN((maxDays-minDays+1)*Day)) }

	solo := w.newGroup(GSolo)
	mob := w.newGroup(GMobile)
	mob.Net = w.mobile
	for i := 0; i < cfg.Solos; i++ {
		created := past(3, 700)
		net, g := w.newIdent(Network), solo
		if r.Float64() < cfg.Mobile {
			net, g = w.mobile, mob
		}
		ids := []int{w.newIdent(Device), w.newIdent(Card), w.newIdent(Phone), net}
		w.signup(g.ID, ids, created, created+10+r.IntN(50))
	}
	for fi, size := range cfg.Families {
		g := w.newGroup(GFamily)
		g.Net, g.Dev, g.Card = w.newIdent(Network), w.newIdent(Device), w.newIdent(Card)
		g.Recent = fi == 2 // one family joined a couple of weeks ago
		for m := 0; m < size; m++ {
			created := past(60, 900)
			if g.Recent {
				created = past(5, 25)
			}
			ids := []int{w.newIdent(Device), w.newIdent(Phone), g.Net}
			if m < 3 {
				ids = append(ids, g.Dev) // the home tablet
			}
			if m == 0 || m == size-1 {
				ids = append(ids, g.Card) // a parent's card, also used by a kid
			} else {
				ids = append(ids, w.newIdent(Card))
			}
			w.signup(g.ID, ids, created, created+10+r.IntN(50))
		}
	}
	for oi, size := range cfg.Offices {
		g := w.newGroup(GOffice)
		g.Net = w.newIdent(Network)
		if oi == 0 {
			g.Card = w.newIdent(Card) // corporate card for business orders
		}
		for m := 0; m < size; m++ {
			created := past(30, 1000)
			ids := []int{w.newIdent(Device), w.newIdent(Card), w.newIdent(Phone), g.Net}
			if g.Card != 0 && m < 3 {
				ids = append(ids, g.Card)
			}
			w.signup(g.ID, ids, created, created+10+r.IntN(50))
		}
	}
	return w
}

func (w *World) schedule(it item) { w.queue = append(w.queue, it) }

func price(r *rand.Rand) int { return 4000 + 500*r.IntN(23) } // 4 000 – 15 000 ₸

// background: honest people buy, use promo codes (sometimes mistyping one),
// register and invite friends.
func (w *World) background() {
	r := w.rng
	pick := func() int { return w.honest[r.IntN(len(w.honest))] }
	if r.Float64() < w.cfg.BuyRate && len(w.honest) > 0 {
		w.schedule(item{at: w.now, op: opAct, acc: pick(), act: Buy, price: price(r)})
	}
	if r.Float64() < w.cfg.PromoRate && len(w.honest) > 0 {
		a := pick()
		if r.Float64() < 0.2 { // a typo first
			w.schedule(item{at: w.now, op: opAct, acc: a, act: Promo, ok: false})
		}
		w.schedule(item{at: w.now, op: opAct, acc: a, act: Promo, val: PromoValue, ok: true, price: price(r)})
	}
	if w.signups < w.cfg.MaxSignups && len(w.accs) < MaxAccounts && r.Float64() < w.cfg.SignupRate {
		w.signups++
		net, g := w.newIdent(Network), w.groups[0]
		if r.Float64() < w.cfg.Mobile*0.8 {
			net, g = w.mobile, w.groups[1]
		}
		a := w.signup(g.ID, []int{w.newIdent(Device), w.newIdent(Card), w.newIdent(Phone), net}, w.now, never)
		w.schedule(item{at: w.now + 1 + r.IntN(4), op: opAct, acc: a.ID, act: Newcomer, val: NewcomerValue, price: price(r)})
	}
	if w.signups < w.cfg.MaxSignups && len(w.accs) < MaxAccounts && r.Float64() < w.cfg.EdgeRate {
		w.signups++
		w.honestEdge(r)
	}
	if w.signups < w.cfg.MaxSignups && len(w.accs) < MaxAccounts && len(w.honest) > 0 && r.Float64() < w.cfg.ReferRate {
		w.signups++
		inv := w.Acc(pick())
		net, g := w.newIdent(Network), w.groups[0]
		if ig := w.Group(inv.Group); ig.Kind == GOffice && r.IntN(2) == 0 {
			net, g = ig.Net, ig // a colleague: same office NAT, nothing else shared
		}
		a := w.signup(g.ID, []int{w.newIdent(Device), w.newIdent(Card), w.newIdent(Phone), net}, w.now, never)
		w.schedule(item{at: w.now + 2 + r.IntN(5), op: opAct, acc: a.ID, act: Referral, val: ReferralValue, invID: inv.ID, price: price(r)})
	}
}

// honestEdge: honest situations that share a strong identifier with someone
// else — a second-hand phone (the device fingerprint of its previous owner)
// or a new family member on the home tablet. They are what keeps a graph
// rule honest: some of them will get an extra check.
func (w *World) honestEdge(r *rand.Rand) {
	if r.IntN(3) > 0 {
		var solos []int
		for _, id := range w.honest {
			if g := w.Group(w.Acc(id).Group); g.Kind == GSolo || g.Kind == GMobile {
				solos = append(solos, id)
			}
		}
		if len(solos) == 0 {
			return
		}
		prev := w.Acc(solos[r.IntN(len(solos))])
		dev := 0
		for _, x := range prev.IDs {
			if w.Ident(x).Kind == Device {
				dev = x
			}
		}
		a := w.signup(w.groups[0].ID, []int{dev, w.newIdent(Card), w.newIdent(Phone), w.newIdent(Network)}, w.now, never)
		w.schedule(item{at: w.now + 1 + r.IntN(4), op: opAct, acc: a.ID, act: Newcomer, val: NewcomerValue, price: price(r)})
		return
	}
	// a family grows rarely: not twice within a few days, not beyond five
	var fams []*Group
	for _, g := range w.families() {
		if len(g.Members) < 5 && g.grown < w.now-3*Day {
			fams = append(fams, g)
		}
	}
	if len(fams) == 0 {
		return
	}
	g := fams[r.IntN(len(fams))]
	g.grown = w.now
	card := g.Card
	if r.IntN(2) == 0 {
		card = w.newIdent(Card)
	}
	a := w.signup(g.ID, []int{g.Dev, card, w.newIdent(Phone), g.Net}, w.now, never)
	w.schedule(item{at: w.now + 1 + r.IntN(4), op: opAct, acc: a.ID, act: Newcomer, val: NewcomerValue, price: price(r)})
}

// due removes and returns the items scheduled for now, in schedule order.
func (w *World) due() []item {
	var out []item
	keep := w.queue[:0]
	for _, it := range w.queue {
		if it.at <= w.now {
			out = append(out, it)
		} else {
			keep = append(keep, it)
		}
	}
	for i := len(keep); i < len(w.queue); i++ {
		w.queue[i] = item{}
	}
	w.queue = keep
	return out
}

// Step advances the world by one tick and returns the actions to decide on.
func (w *World) Step() []Action {
	w.now++
	w.background()
	var acts []Action
	for _, it := range w.due() {
		switch it.op {
		case opSignup:
			if len(w.accs) >= MaxAccounts {
				continue
			}
			a := w.signup(it.group, it.ids, it.created, it.histNew)
			if it.camp != nil {
				it.camp.setLocal(it.local, a.ID)
			}
		case opAct:
			id := it.acc
			if it.camp != nil {
				id = it.camp.local(it.local)
			}
			if id == 0 {
				continue // its signup was dropped (world full)
			}
			a := Action{Kind: it.act, Acc: id, Value: it.val, Valid: it.ok, Camp: it.camp, Price: it.price}
			if it.act == Referral {
				a.Inviter = it.invID
				if it.camp != nil && it.inv >= 0 {
					a.Inviter = it.camp.local(it.inv)
				}
				if a.Inviter == 0 {
					continue
				}
			}
			if it.act == Promo && !it.ok {
				acc := w.Acc(id)
				acc.fails = appendCapped(acc.fails, w.now)
			}
			if it.act == Newcomer {
				acc := w.Acc(id)
				acc.tries = appendCapped(acc.tries, w.now)
			}
			acts = append(acts, a)
		}
	}
	for _, c := range w.camps {
		c.update(w)
	}
	return acts
}

func appendCapped(ts []int, t int) []int {
	ts = append(ts, t)
	if len(ts) > 64 {
		ts = ts[len(ts)-64:]
	}
	return ts
}

// TakeAdditions drains what the page has not seen yet.
func (w *World) TakeAdditions() (groups, accs, idents []int, edges [][2]int, full bool) {
	groups, accs, idents, edges, full = w.addG, w.addA, w.addX, w.addE, w.full
	w.addG, w.addA, w.addX, w.addE, w.full = nil, nil, nil, nil, false
	return
}
