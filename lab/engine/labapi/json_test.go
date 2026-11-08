package labapi

import (
	"encoding/json"
	"math"
	"testing"
)

func TestJSONWriter(t *testing.T) {
	const tricky = `a"b\c` + "\n<é>&\x01"
	var j JSON
	j.Obj().KInt("t", 12).KStr("s", tricky).KFloat("f", 0.25).KFloat("nan", math.NaN()).KBool("b", true).
		Key("xs").Arr().Int(1).Obj().EndObj().Arr().EndArr().Int(-3).EndArr().Key("u").Uint(1 << 63).EndObj()
	var got map[string]any
	if err := json.Unmarshal(j.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON %s: %v", j.Bytes(), err)
	}
	if got["s"] != tricky || got["f"] != 0.25 || got["nan"] != 0.0 || got["b"] != true {
		t.Fatalf("round trip mismatch: %s", j.Bytes())
	}
	if xs := got["xs"].([]any); len(xs) != 4 {
		t.Fatalf("array: %s", j.Bytes())
	}
}

func TestParseFlat(t *testing.T) {
	f, err := ParseFlat([]byte(` { "workers" : 4, "rate":0.1, "on":true, "view":"na\"ive", "x": null } `))
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := f.Int("workers", 0); n != 4 {
		t.Fatalf("workers=%d", n)
	}
	if r, _ := f.Float("rate", 0); r != 0.1 {
		t.Fatalf("rate=%v", r)
	}
	if b, _ := f.Bool("on", false); !b {
		t.Fatal("on")
	}
	if f.Str("view", "") != `na"ive` || f.Has("x") || f.Str("missing", "d") != "d" {
		t.Fatalf("strings: %#v", f)
	}
	for _, bad := range []string{`[1]`, `{"a":{"b":1}}`, `{"a":[1]}`, `{"a" 1}`, `{"a":1,}`, `{"a":1} x`, `{"a":"x}`} {
		if _, err := ParseFlat([]byte(bad)); err == nil {
			t.Errorf("ParseFlat(%s) should fail", bad)
		}
	}
	if f, err := ParseFlat(nil); err != nil || len(f) != 0 {
		t.Fatal("empty input is an empty object")
	}
	if _, err := f.Int("rate", 0); err == nil {
		t.Fatal("0.1 is not an integer")
	}
}

type panicky struct{}

func (panicky) Step(int) ([]byte, error)               { panic("boom") }
func (panicky) Command(string, []byte) ([]byte, error) { return nil, nil }

func TestPanicBecomesError(t *testing.T) {
	Register("test-panicky", func([]byte) (Demo, error) { return panicky{}, nil })
	id, err := Create("test-panicky", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Step(id, 1); err == nil {
		t.Fatal("a panic inside a demo must come back as an error")
	}
	if _, err := Step(id+100, 1); err == nil {
		t.Fatal("unknown id must be an error")
	}
}
