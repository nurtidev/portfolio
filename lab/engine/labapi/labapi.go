// Package labapi is the thin, platform-neutral contract between the lab demos
// and whatever drives them: the WebAssembly bridge in the browser (cmd/wasm)
// or plain Go tests.
//
// Every demo is a deterministic simulation. The driver creates an instance
// from a JSON config, advances it tick by tick with Step and pokes it with
// named commands. All data crossing the boundary is JSON, so the browser side
// never depends on Go types and a demo can be tested without a browser.
package labapi

import (
	"errors"
	"sort"
	"strconv"
	"sync"
)

// Version is bumped whenever the frame format of any demo changes in a way
// the page has to know about.
const Version = "1"

// MaxStep caps how many ticks one Step call may advance, so a background tab
// that wakes up with a huge time delta cannot freeze the page.
const MaxStep = 600

// Demo is one running simulation.
type Demo interface {
	// Step advances the simulation by n ticks (n may be 0) and returns the
	// current frame as JSON.
	Step(n int) ([]byte, error)
	// Command applies a named action. arg is JSON (may be empty). The result
	// is JSON as well; most commands return the fresh frame.
	Command(name string, arg []byte) ([]byte, error)
}

// Factory builds a demo from its JSON config (may be empty for defaults).
type Factory func(cfg []byte) (Demo, error)

var (
	mu        sync.Mutex
	factories = map[string]Factory{}
	instances = map[int]Demo{}
	nextID    = 1
)

// Register makes a demo available under name. Call it from an init func of
// the demo package.
func Register(name string, f Factory) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := factories[name]; dup {
		panic("labapi: demo registered twice: " + name)
	}
	factories[name] = f
}

// Demos lists registered demo names in stable order.
func Demos() []string {
	mu.Lock()
	defer mu.Unlock()
	names := make([]string, 0, len(factories))
	for n := range factories {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// ErrUnknown is returned for an unknown demo name or instance id.
var ErrUnknown = errors.New("labapi: unknown demo or instance")

// Create builds a new instance and returns its id.
func Create(name string, cfg []byte) (id int, err error) {
	mu.Lock()
	f, ok := factories[name]
	mu.Unlock()
	if !ok {
		return 0, wrapUnknown(strconv.Quote(name))
	}
	defer recoverInto(&err)
	d, err := f(cfg)
	if err != nil {
		return 0, err
	}
	mu.Lock()
	defer mu.Unlock()
	id = nextID
	nextID++
	instances[id] = d
	return id, nil
}

// Step advances instance id by n ticks (clamped to [0, MaxStep]).
func Step(id, n int) (out []byte, err error) {
	d, err := lookup(id)
	if err != nil {
		return nil, err
	}
	if n < 0 {
		n = 0
	}
	if n > MaxStep {
		n = MaxStep
	}
	defer recoverInto(&err)
	return d.Step(n)
}

// Command sends a named command to instance id.
func Command(id int, name string, arg []byte) (out []byte, err error) {
	d, err := lookup(id)
	if err != nil {
		return nil, err
	}
	defer recoverInto(&err)
	return d.Command(name, arg)
}

// Destroy drops instance id. Unknown ids are ignored.
func Destroy(id int) {
	mu.Lock()
	defer mu.Unlock()
	delete(instances, id)
}

func lookup(id int) (Demo, error) {
	mu.Lock()
	defer mu.Unlock()
	d, ok := instances[id]
	if !ok {
		return nil, wrapUnknown("id " + strconv.Itoa(id))
	}
	return d, nil
}

// recoverInto turns a panic inside a demo into an error. In WebAssembly an
// unrecovered panic kills the whole Go runtime and every demo on the page.
func recoverInto(err *error) {
	if r := recover(); r != nil {
		msg := "?"
		switch v := r.(type) {
		case string:
			msg = v
		case error:
			msg = v.Error()
		}
		*err = errors.New("labapi: demo panicked: " + msg)
	}
}

type unknownErr struct{ what string }

func (e unknownErr) Error() string { return ErrUnknown.Error() + ": " + e.what }
func (e unknownErr) Unwrap() error { return ErrUnknown }

func wrapUnknown(what string) error { return unknownErr{what} }
