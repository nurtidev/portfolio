//go:build js && wasm

// Command wasm exposes the lab demos to the page as globalThis.labEngine.
//
//	labEngine.version                      frame format version
//	labEngine.goVersion                    Go toolchain that built the binary
//	labEngine.demos()                      ["reliability", ...]
//	labEngine.create(name, cfgJSON) → '{"id":1}'
//	labEngine.step(id, ticks)       → frameJSON
//	labEngine.command(id, name, argJSON) → frameJSON
//	labEngine.destroy(id)
//
// Every call returns a JSON string; failures are {"error": "..."}. Nothing
// panics across the boundary: a panic inside a js.FuncOf would stop the Go
// runtime and every demo on the page with it.
// Build: lab/build.sh (GOOS=js GOARCH=wasm, -ldflags="-s -w").
package main

import (
	"errors"
	"runtime"
	"strconv"
	"syscall/js"

	"github.com/nurtidev/portfolio/lab/engine/labapi"

	// Demos register themselves in init(). Add new demo packages here.
	_ "github.com/nurtidev/portfolio/lab/engine/antifraud"
	_ "github.com/nurtidev/portfolio/lab/engine/reliability"
	_ "github.com/nurtidev/portfolio/lab/engine/spikes"
)

func main() {
	api := js.Global().Get("Object").New()
	api.Set("version", labapi.Version)
	api.Set("goVersion", runtime.Version())

	api.Set("demos", js.FuncOf(func(js.Value, []js.Value) any {
		names := labapi.Demos()
		out := make([]any, len(names))
		for i, n := range names {
			out[i] = n
		}
		return js.ValueOf(out)
	}))

	api.Set("create", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 1 {
			return errJSON("create(name, cfgJSON): name is required")
		}
		cfg := ""
		if len(args) > 1 && args[1].Type() == js.TypeString {
			cfg = args[1].String()
		}
		id, err := labapi.Create(args[0].String(), []byte(cfg))
		if err != nil {
			return string(labapi.ErrorJSON(err))
		}
		return `{"id":` + strconv.Itoa(id) + `}`
	}))

	api.Set("step", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 2 {
			return errJSON("step(id, ticks): two arguments required")
		}
		b, err := labapi.Step(args[0].Int(), args[1].Int())
		if err != nil {
			return string(labapi.ErrorJSON(err))
		}
		return string(b)
	}))

	api.Set("command", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 2 {
			return errJSON("command(id, name, argJSON): id and name required")
		}
		arg := ""
		if len(args) > 2 && args[2].Type() == js.TypeString {
			arg = args[2].String()
		}
		b, err := labapi.Command(args[0].Int(), args[1].String(), []byte(arg))
		if err != nil {
			return string(labapi.ErrorJSON(err))
		}
		return string(b)
	}))

	api.Set("destroy", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) > 0 {
			labapi.Destroy(args[0].Int())
		}
		return nil
	}))

	js.Global().Set("labEngine", api)
	if ready := js.Global().Get("onLabEngineReady"); ready.Type() == js.TypeFunction {
		ready.Invoke(api)
	}
	select {} // keep the exported functions alive
}

func errJSON(msg string) string {
	return string(labapi.ErrorJSON(errors.New(msg)))
}
