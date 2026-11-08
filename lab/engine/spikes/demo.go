package spikes

import (
	"errors"
	"strconv"

	"github.com/nurtidev/portfolio/lab/engine/labapi"
)

// DemoName is the name the page uses: labEngine.create("spikes", cfg).
const DemoName = "spikes"

func init() {
	labapi.Register(DemoName, func(cfg []byte) (labapi.Demo, error) {
		d, err := ParseConfig(cfg)
		if err != nil {
			return nil, err
		}
		d.world()
		return d, nil
	})
}

// Demo holds the live world and, once opened, the backtest. Changing the
// client profile or the budget refits both detectors (the worlds are rebuilt
// from their seeds: same stream, new thresholds).
type Demo struct {
	seed   uint64
	prof   int
	budget float64
	topic  int
	mode   string // live | backtest
	live   *World
	bt     *World
	full   bool // the next frame carries the whole chart window
}

// ParseConfig reads {"seed": 7, "profile": "bank", "budget": 1, "topic": 2,
// "mode": "live"}; every field is optional.
func ParseConfig(b []byte) (*Demo, error) {
	d := &Demo{seed: 7, budget: 1, topic: 2, mode: "live", full: true}
	f, err := labapi.ParseFlat(b)
	if err != nil {
		return nil, err
	}
	if d.seed, err = f.Uint("seed", d.seed); err != nil {
		return nil, err
	}
	if err := d.setProfile(f.Str("profile", "bank")); err != nil {
		return nil, err
	}
	if d.budget, err = f.Float("budget", d.budget); err != nil {
		return nil, err
	}
	if d.budget <= 0 || d.budget > 10 {
		return nil, errors.New("spikes: budget must be in (0, 10] false alarms per day")
	}
	if d.topic, err = f.Int("topic", d.topic); err != nil {
		return nil, err
	}
	if d.topic < 0 || d.topic >= NTopics {
		return nil, errors.New("spikes: topic out of range")
	}
	if err := d.setMode(f.Str("mode", d.mode)); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *Demo) setProfile(name string) error {
	p, ok := profileIndex(name)
	if !ok {
		return errors.New("spikes: unknown profile " + strconv.Quote(name))
	}
	d.prof = p
	return nil
}

func (d *Demo) setMode(m string) error {
	if m != "live" && m != "backtest" {
		return errors.New("spikes: unknown mode " + strconv.Quote(m))
	}
	d.mode = m
	return nil
}

// world returns the active world, building it on first use.
func (d *Demo) world() *World {
	if d.mode == "backtest" {
		if d.bt == nil {
			d.bt = NewBacktest(BTSeed, d.prof, d.budget, -1)
		}
		return d.bt
	}
	if d.live == nil {
		d.live = NewLive(d.seed, d.prof, d.budget)
	}
	return d.live
}

// Frame of the active world.
func (d *Demo) Frame() Frame {
	f := d.world().frame(d.mode, d.topic, d.full)
	d.full = false
	return f
}

// Step implements labapi.Demo.
func (d *Demo) Step(n int) ([]byte, error) {
	d.world().Run(n)
	return d.Frame().JSON(), nil
}

// Command implements labapi.Demo. Commands:
//
//	topic     {"i": 3}            chart and actions apply to this topic
//	res       {}                  start a resonance in the topic (live)
//	planned   {}                  publish a press release in the topic (live)
//	redeliver {}                  deliver the topic's last 20 minutes again (live)
//	profile   {"p": "shop"}       client profile: refit both detectors
//	budget    {"b": 2}            false alarms per day: refit both detectors
//	mode      {"m": "backtest"}   live | backtest
//	skip      {"to": 180}         run until this minute of the day (live)
//	end       {}                  run the backtest to its end
//	reset     {"seed": 8}         rebuild the active world
//	chart     {}                  next frame carries the whole chart window
func (d *Demo) Command(name string, arg []byte) ([]byte, error) {
	a, err := labapi.ParseFlat(arg)
	if err != nil {
		return nil, err
	}
	w := d.world()
	switch name {
	case "topic":
		i, err := a.Int("i", -1)
		if err != nil {
			return nil, err
		}
		if i < 0 || i >= NTopics {
			return nil, errors.New("spikes: topic out of range")
		}
		d.topic = i
		d.full = true
	case "res":
		w.StartRes(d.topic)
	case "planned":
		w.PressRelease(d.topic)
	case "redeliver":
		w.Redeliver(d.topic)
	case "profile":
		if err := d.setProfile(a.Str("p", "")); err != nil {
			return nil, err
		}
		d.live, d.bt, d.full = nil, nil, true
	case "budget":
		b, err := a.Float("b", 0)
		if err != nil {
			return nil, err
		}
		if b <= 0 || b > 10 {
			return nil, errors.New("spikes: budget must be in (0, 10]")
		}
		d.budget = b
		d.live, d.bt, d.full = nil, nil, true
	case "mode":
		if err := d.setMode(a.Str("m", "")); err != nil {
			return nil, err
		}
		d.full = true
	case "skip":
		to, err := a.Int("to", -1)
		if err != nil {
			return nil, err
		}
		if to < 0 || to >= DayMin {
			return nil, errors.New("spikes: skip.to is a minute of the day")
		}
		if w.gen != nil {
			for k := 0; k < DayMin; k++ {
				w.Tick()
				if w.now%DayMin == to {
					break
				}
			}
		}
		d.full = true
	case "end":
		if w.gen == nil {
			w.RunTo(w.to)
		}
		d.full = true
	case "reset":
		if d.mode == "live" {
			if d.seed, err = a.Uint("seed", d.seed); err != nil {
				return nil, err
			}
			d.live = nil
		} else {
			d.bt = nil
		}
		d.full = true
	case "chart":
		d.full = true
	default:
		return nil, errors.New("spikes: unknown command " + strconv.Quote(name))
	}
	return d.Frame().JSON(), nil
}
