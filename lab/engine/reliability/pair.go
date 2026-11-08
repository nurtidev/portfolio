package reliability

import (
	"errors"
	"math/rand/v2"
	"strconv"

	"github.com/nurtidev/portfolio/lab/engine/labapi"
)

// DemoName is the name the page uses: labEngine.create("reliability", cfg).
const DemoName = "reliability"

func init() {
	labapi.Register(DemoName, func(cfg []byte) (labapi.Demo, error) {
		c, err := ParseConfig(cfg)
		if err != nil {
			return nil, err
		}
		return NewPair(c), nil
	})
}

// Pair runs the naive and the reliable implementation side by side on the same
// stream of operations and the same faults. Arrivals and chaos come from two
// RNG streams owned by the Pair, so both sides get identical input.
type Pair struct {
	cfg       Config
	sims      [2]*Sim // indexed by Mode
	view      Mode
	arrivals  *rand.Rand
	chaos     *rand.Rand
	chaosOn   bool
	chaosRate float64 // faults per tick when chaos is on
	nextOp    int
	spikeLeft int
	paused    bool
}

// ChaosRate is the default probability of a random fault per tick (about one
// every four seconds of model time). Spikes are not part of chaos: they have
// their own button and would bury every other effect under a backlog.
const ChaosRate = 0.025

// NewPair builds both sides from one config.
func NewPair(cfg Config) *Pair {
	cfg.normalize()
	view, _ := ParseMode(cfg.View)
	return &Pair{
		cfg:       cfg,
		sims:      [2]*Sim{NewSim(Naive, cfg), NewSim(Reliable, cfg)},
		view:      view,
		arrivals:  rand.New(rand.NewPCG(cfg.Seed, 1)),
		chaos:     rand.New(rand.NewPCG(cfg.Seed, 2)),
		chaosRate: ChaosRate,
		nextOp:    1001,
	}
}

// Sim returns one side.
func (p *Pair) Sim(m Mode) *Sim { return p.sims[m] }

// Now is the current tick (both sides are in lockstep).
func (p *Pair) Now() int { return p.sims[0].now }

// Tick advances both sides by one tick.
func (p *Pair) Tick() {
	n := 0
	if p.spikeLeft > 0 {
		k := (SpikeSize + SpikeTicks - 1) / SpikeTicks
		if k > p.spikeLeft {
			k = p.spikeLeft
		}
		n += k
		p.spikeLeft -= k
	}
	// Bernoulli arrivals per sub-slot keep the stream deterministic and
	// roughly Poisson for small rates.
	for r := p.cfg.Rate; r > 0; r-- {
		if p.arrivals.Float64() < min(r, 1) {
			n++
		}
	}
	for i := 0; i < n; i++ {
		id := p.nextOp
		p.nextOp++
		for _, s := range p.sims {
			s.Submit(id)
		}
	}
	if p.chaosOn {
		p.chaosTick()
	}
	for _, s := range p.sims {
		s.Tick()
	}
}

// Run advances n ticks.
func (p *Pair) Run(n int) {
	for i := 0; i < n; i++ {
		p.Tick()
	}
}

// Inject applies a fault to both sides.
func (p *Pair) Inject(f Fault) {
	if f == Spike {
		p.spikeLeft += SpikeSize
		for _, s := range p.sims {
			s.emit(evSpike, lvWarn, nil, 0, SpikeSize)
		}
		return
	}
	for _, s := range p.sims {
		s.Inject(f)
	}
}

// SetChaos turns random faults on or off; rate <= 0 keeps the current rate.
func (p *Pair) SetChaos(on bool, rate float64) {
	p.chaosOn = on
	if rate > 0 {
		p.chaosRate = rate
	}
}

// SetBrokerDown, SetExtSlow apply a manual toggle to both sides.
func (p *Pair) SetBrokerDown(v bool) {
	for _, s := range p.sims {
		s.SetBrokerDown(v)
	}
}

func (p *Pair) SetExtSlow(v bool) {
	for _, s := range p.sims {
		s.SetExtSlow(v)
	}
}

// SetRate changes the arrival rate (operations per tick).
func (p *Pair) SetRate(r float64) {
	p.cfg.Rate = max(0, min(r, 1))
}

// Calm stops chaos and clears all faults on both sides.
func (p *Pair) Calm() {
	p.chaosOn = false
	p.spikeLeft = 0
	for _, s := range p.sims {
		s.Calm()
	}
}

type chaosFault struct {
	f      Fault
	weight int
}

var chaosTable = []chaosFault{
	{CrashBeforeCmd, 2}, {CrashMidSend, 1}, {CrashAfterCmd, 3}, {CrashBeforeSave, 2},
	{LinkDrop, 3}, {CmdLost, 1}, {DupDelivery, 3}, {ClientRetry, 2},
	{"broker_outage", 1}, {"ext_slow", 1},
}

var chaosTotal = func() int {
	n := 0
	for _, c := range chaosTable {
		n += c.weight
	}
	return n
}()

func (p *Pair) chaosTick() {
	if p.chaos.Float64() >= p.chaosRate {
		return
	}
	pick := p.chaos.IntN(chaosTotal)
	for _, c := range chaosTable {
		if pick < c.weight {
			switch c.f {
			case "broker_outage":
				d := 20 + p.chaos.IntN(60)
				for _, s := range p.sims {
					s.BrokerOutage(d)
				}
			case "ext_slow":
				d := 30 + p.chaos.IntN(40)
				for _, s := range p.sims {
					s.ExtSlowFor(d)
				}
			default:
				p.Inject(c.f)
			}
			return
		}
		pick -= c.weight
	}
}

// ── labapi.Demo ───────────────────────────────────────────────────────────

// ParseConfig reads {"workers": 3, "rate": 0.05, "seed": 42, "view": "reliable"};
// every field is optional.
func ParseConfig(b []byte) (Config, error) {
	c := DefaultConfig()
	f, err := labapi.ParseFlat(b)
	if err != nil {
		return c, err
	}
	if c.Workers, err = f.Int("workers", c.Workers); err != nil {
		return c, err
	}
	if c.Rate, err = f.Float("rate", c.Rate); err != nil {
		return c, err
	}
	if c.Seed, err = f.Uint("seed", c.Seed); err != nil {
		return c, err
	}
	c.View = f.Str("view", c.View)
	c.normalize()
	return c, nil
}

// Step implements labapi.Demo.
func (p *Pair) Step(n int) ([]byte, error) {
	if !p.paused {
		p.Run(n)
	}
	return p.Frame().JSON(), nil
}

func errf(msg, what string) error {
	return errors.New("reliability: " + msg + " " + strconv.Quote(what))
}

// Command implements labapi.Demo. Commands:
//
//	inject {"fault": "crash_after_cmd"}     one-shot fault (see Faults)
//	broker {"on": false}                    broker available or not
//	slow   {"on": true}                     external system slow or not
//	chaos  {"on": true, "rate": 0.05}       random faults
//	rate   {"rate": 0.1}                    new operations per tick
//	view   {"view": "naive"}                which side the frame shows
//	pause  {"on": true}
//	reset  {"seed": 7, "workers": 4}        fresh world, no faults; keeps pause
func (p *Pair) Command(name string, arg []byte) ([]byte, error) {
	a, err := labapi.ParseFlat(arg)
	if err != nil {
		return nil, err
	}
	on, err := a.Bool("on", false)
	if err != nil {
		return nil, err
	}
	switch name {
	case "inject":
		f := Fault(a.Str("fault", ""))
		if !f.valid() {
			return nil, errf("unknown fault", string(f))
		}
		p.Inject(f)
	case "broker":
		p.SetBrokerDown(!on)
	case "slow":
		p.SetExtSlow(on)
	case "chaos":
		r, err := a.Float("rate", 0)
		if err != nil {
			return nil, err
		}
		p.SetChaos(on, r)
	case "rate":
		if !a.Has("rate") {
			return nil, errors.New("reliability: rate needs a value")
		}
		r, err := a.Float("rate", 0)
		if err != nil {
			return nil, err
		}
		p.SetRate(r)
	case "view":
		v := a.Str("view", "")
		m, ok := ParseMode(v)
		if !ok {
			return nil, errf("unknown view", v)
		}
		p.view = m
		p.cfg.View = v
	case "pause":
		p.paused = on
	case "reset":
		c := p.cfg
		if c.Seed, err = a.Uint("seed", c.Seed); err != nil {
			return nil, err
		}
		if c.Workers, err = a.Int("workers", c.Workers); err != nil {
			return nil, err
		}
		paused := p.paused
		*p = *NewPair(c)
		p.paused = paused
	default:
		return nil, errf("unknown command", name)
	}
	return p.Frame().JSON(), nil
}
