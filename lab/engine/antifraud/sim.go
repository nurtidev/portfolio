package antifraud

import (
	"errors"
	"strconv"

	"github.com/nurtidev/portfolio/lab/engine/labapi"
)

// DemoName is the name the page uses: labEngine.create("antifraud", cfg).
const DemoName = "antifraud"

func init() {
	labapi.Register(DemoName, func(cfg []byte) (labapi.Demo, error) {
		c, err := ParseConfig(cfg)
		if err != nil {
			return nil, err
		}
		return NewSim(c), nil
	})
}

// Sim runs one world and both decision sides in lockstep: every action goes
// to the naive side and to the graph side; each keeps its own state.
type Sim struct {
	cfg    Config
	w      *World
	sides  [2]*Side
	view   Mode
	quiet  bool
	paused bool
	epoch  int
}

// NewSim builds a world from cfg.
func NewSim(cfg Config) *Sim {
	cfg.normalize()
	view, _ := ParseMode(cfg.View)
	return &Sim{
		cfg:   cfg,
		w:     NewWorld(cfg),
		sides: [2]*Side{newSide(Naive, cfg.Seed), newSide(Graph, cfg.Seed)},
		view:  view,
		quiet: cfg.Quiet,
	}
}

// World returns the shared world.
func (s *Sim) World() *World { return s.w }

// Side returns one decision side.
func (s *Sim) Side(m Mode) *Side { return s.sides[m] }

// Now is the current tick.
func (s *Sim) Now() int { return s.w.now }

// Tick advances one minute of model time.
func (s *Sim) Tick() {
	acts := s.w.Step()
	for _, a := range acts {
		for _, sd := range s.sides {
			sd.Handle(s.w, a, s.quiet)
		}
	}
	for _, sd := range s.sides {
		sd.Tick(s.w)
	}
}

// Run advances n ticks.
func (s *Sim) Run(n int) {
	for i := 0; i < n; i++ {
		s.Tick()
	}
}

// Launch starts a campaign and notes it in both feeds.
func (s *Sim) Launch(k CampKind) (*Campaign, error) {
	c, err := s.w.Launch(k)
	if err != nil {
		return nil, err
	}
	for _, sd := range s.sides {
		lv := lvInfo
		if k.Abuse() {
			lv = lvWarn
		}
		sd.emit(Event{T: s.w.now, K: "camp", L: lv, C: c.ID, CK: k.String(), G: c.Group})
	}
	return c, nil
}

// Finish settles all holds (tests).
func (s *Sim) Finish() {
	for _, sd := range s.sides {
		sd.Finish(s.w)
	}
}

// ParseConfig reads {"seed": 42, "view": "graph", "quiet": false}; every
// field is optional.
func ParseConfig(b []byte) (Config, error) {
	c := DefaultConfig()
	f, err := labapi.ParseFlat(b)
	if err != nil {
		return c, err
	}
	if c.Seed, err = f.Uint("seed", c.Seed); err != nil {
		return c, err
	}
	if c.Quiet, err = f.Bool("quiet", c.Quiet); err != nil {
		return c, err
	}
	c.View = f.Str("view", c.View)
	c.normalize()
	return c, nil
}

// Step implements labapi.Demo.
func (s *Sim) Step(n int) ([]byte, error) {
	if !s.paused {
		s.Run(n)
	}
	return s.Frame().JSON(), nil
}

func errf(msg, what string) error {
	return errors.New("antifraud: " + msg + " " + strconv.Quote(what))
}

// Command implements labapi.Demo. Commands:
//
//	attack  {"kind": "farm"}      farm | promo | ring | rereg | family | office | famref
//	view    {"view": "naive"}     which side the page shows (both always run)
//	quiet   {"on": true}          record decisions without applying them
//	pause   {"on": true}
//	inspect {"a": 1043}           → {"inspect": {...}} (not a frame; events stay queued)
//	reset   {"seed": 7}           fresh world; keeps view, quiet and pause
func (s *Sim) Command(name string, arg []byte) ([]byte, error) {
	a, err := labapi.ParseFlat(arg)
	if err != nil {
		return nil, err
	}
	on, err := a.Bool("on", false)
	if err != nil {
		return nil, err
	}
	switch name {
	case "attack":
		k, ok := ParseCamp(a.Str("kind", ""))
		if !ok {
			return nil, errf("unknown scenario", a.Str("kind", ""))
		}
		if _, err := s.Launch(k); err != nil {
			return nil, err
		}
	case "view":
		v := a.Str("view", "")
		m, ok := ParseMode(v)
		if !ok {
			return nil, errf("unknown view", v)
		}
		s.view = m
		s.cfg.View = v
	case "quiet":
		s.quiet = on
		s.cfg.Quiet = on
	case "pause":
		s.paused = on
	case "inspect":
		id, err := a.Int("a", 0)
		if err != nil {
			return nil, err
		}
		if id < FirstAccount || id >= FirstAccount+len(s.w.accs) {
			return nil, errf("unknown account", strconv.Itoa(id))
		}
		return s.Inspect(id), nil
	case "reset":
		c := s.cfg
		if c.Seed, err = a.Uint("seed", c.Seed); err != nil {
			return nil, err
		}
		paused, epoch := s.paused, s.epoch
		*s = *NewSim(c)
		s.paused, s.epoch = paused, epoch+1
	default:
		return nil, errf("unknown command", name)
	}
	return s.Frame().JSON(), nil
}
