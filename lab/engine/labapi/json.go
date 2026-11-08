package labapi

// Minimal JSON for the wasm boundary. encoding/json and fmt pull reflection
// into the binary and cost about a megabyte of engine.wasm; frames are small
// and their shape is fixed, so demos write them by hand with JSON, and read
// their flat configs/arguments with ParseFlat. Tests may still use
// encoding/json to check the hand-written output.

import (
	"errors"
	"math"
	"strconv"
)

// JSON is an append-only JSON writer. It inserts commas itself; the caller
// only has to open and close objects/arrays in order.
//
//	var j labapi.JSON
//	j.Obj().KInt("t", 12).Key("xs").Arr().Int(1).Int(2).EndArr().EndObj()
//	j.Bytes() // {"t":12,"xs":[1,2]}
type JSON struct {
	buf  []byte
	need bool // a comma is needed before the next value or key
}

// Bytes returns the encoded document.
func (j *JSON) Bytes() []byte { return j.buf }

func (j *JSON) sep() {
	if j.need {
		j.buf = append(j.buf, ',')
	}
}

func (j *JSON) Obj() *JSON    { j.sep(); j.buf = append(j.buf, '{'); j.need = false; return j }
func (j *JSON) EndObj() *JSON { j.buf = append(j.buf, '}'); j.need = true; return j }
func (j *JSON) Arr() *JSON    { j.sep(); j.buf = append(j.buf, '['); j.need = false; return j }
func (j *JSON) EndArr() *JSON { j.buf = append(j.buf, ']'); j.need = true; return j }

// Key writes an object key; the next call writes its value.
func (j *JSON) Key(k string) *JSON {
	j.sep()
	j.buf = appendString(j.buf, k)
	j.buf = append(j.buf, ':')
	j.need = false
	return j
}

func (j *JSON) Str(s string) *JSON { j.sep(); j.buf = appendString(j.buf, s); j.need = true; return j }
func (j *JSON) Int(n int) *JSON {
	j.sep()
	j.buf = strconv.AppendInt(j.buf, int64(n), 10)
	j.need = true
	return j
}
func (j *JSON) Uint(n uint64) *JSON {
	j.sep()
	j.buf = strconv.AppendUint(j.buf, n, 10)
	j.need = true
	return j
}

// Float writes f with the shortest exact representation; NaN and ±Inf
// (not valid JSON) become 0.
func (j *JSON) Float(f float64) *JSON {
	j.sep()
	if math.IsNaN(f) || math.IsInf(f, 0) {
		f = 0
	}
	j.buf = strconv.AppendFloat(j.buf, f, 'g', -1, 64)
	j.need = true
	return j
}

func (j *JSON) Bool(b bool) *JSON {
	j.sep()
	j.buf = strconv.AppendBool(j.buf, b)
	j.need = true
	return j
}

// Key+value shorthands.
func (j *JSON) KStr(k, v string) *JSON     { return j.Key(k).Str(v) }
func (j *JSON) KInt(k string, v int) *JSON { return j.Key(k).Int(v) }
func (j *JSON) KFloat(k string, v float64) *JSON {
	return j.Key(k).Float(v)
}
func (j *JSON) KBool(k string, v bool) *JSON { return j.Key(k).Bool(v) }

const hexDigits = "0123456789abcdef"

func appendString(b []byte, s string) []byte {
	b = append(b, '"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\\':
			b = append(b, '\\', c)
		case c == '\n':
			b = append(b, '\\', 'n')
		case c == '\r':
			b = append(b, '\\', 'r')
		case c == '\t':
			b = append(b, '\\', 't')
		case c < 0x20 || c == '<' || c == '>' || c == '&':
			b = append(b, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0xf])
		default:
			b = append(b, c) // UTF-8 passes through unchanged
		}
	}
	return append(b, '"')
}

// ErrorJSON renders err as {"error": "..."} for the JS side.
func ErrorJSON(err error) []byte {
	var j JSON
	j.Obj().KStr("error", err.Error()).EndObj()
	return j.Bytes()
}

// Flat is a parsed flat JSON object: every value as its raw text (strings
// unquoted). Nested objects and arrays are rejected.
type Flat map[string]string

// ParseFlat reads {"a": 1, "b": "x", "c": true, "d": null}. Empty input is an
// empty object. It is enough for demo configs and command arguments.
func ParseFlat(b []byte) (Flat, error) {
	out := Flat{}
	p := parser{b: b}
	p.ws()
	if p.eof() {
		return out, nil
	}
	if !p.eat('{') {
		return nil, errBadJSON
	}
	p.ws()
	if p.eat('}') {
		return out, p.end()
	}
	for {
		p.ws()
		k, ok := p.str()
		if !ok {
			return nil, errBadJSON
		}
		p.ws()
		if !p.eat(':') {
			return nil, errBadJSON
		}
		p.ws()
		v, ok := p.value()
		if !ok {
			return nil, errBadJSON
		}
		out[k] = v
		p.ws()
		if p.eat(',') {
			continue
		}
		if p.eat('}') {
			return out, p.end()
		}
		return nil, errBadJSON
	}
}

var errBadJSON = errors.New("labapi: expected a flat JSON object")

// Has reports whether key k is present and not null.
func (f Flat) Has(k string) bool { v, ok := f[k]; return ok && v != "null" }

// Int returns key k as an int, or def when absent.
func (f Flat) Int(k string, def int) (int, error) {
	if !f.Has(k) {
		return def, nil
	}
	n, err := strconv.Atoi(f[k])
	if err != nil {
		return 0, errors.New("labapi: " + k + " must be an integer")
	}
	return n, nil
}

// Uint returns key k as a uint64, or def when absent.
func (f Flat) Uint(k string, def uint64) (uint64, error) {
	if !f.Has(k) {
		return def, nil
	}
	n, err := strconv.ParseUint(f[k], 10, 64)
	if err != nil {
		return 0, errors.New("labapi: " + k + " must be a non-negative integer")
	}
	return n, nil
}

// Float returns key k as a float64, or def when absent.
func (f Flat) Float(k string, def float64) (float64, error) {
	if !f.Has(k) {
		return def, nil
	}
	x, err := strconv.ParseFloat(f[k], 64)
	if err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
		return 0, errors.New("labapi: " + k + " must be a number")
	}
	return x, nil
}

// Bool returns key k as a bool, or def when absent.
func (f Flat) Bool(k string, def bool) (bool, error) {
	if !f.Has(k) {
		return def, nil
	}
	switch f[k] {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, errors.New("labapi: " + k + " must be true or false")
}

// Str returns key k as a string, or def when absent.
func (f Flat) Str(k, def string) string {
	if !f.Has(k) {
		return def
	}
	return f[k]
}

type parser struct {
	b []byte
	i int
}

func (p *parser) eof() bool { return p.i >= len(p.b) }

func (p *parser) ws() {
	for !p.eof() {
		switch p.b[p.i] {
		case ' ', '\t', '\n', '\r':
			p.i++
		default:
			return
		}
	}
}

func (p *parser) eat(c byte) bool {
	if !p.eof() && p.b[p.i] == c {
		p.i++
		return true
	}
	return false
}

func (p *parser) end() error {
	p.ws()
	if !p.eof() {
		return errBadJSON
	}
	return nil
}

func (p *parser) str() (string, bool) {
	if !p.eat('"') {
		return "", false
	}
	var out []byte
	for !p.eof() {
		c := p.b[p.i]
		p.i++
		switch c {
		case '"':
			return string(out), true
		case '\\':
			if p.eof() {
				return "", false
			}
			e := p.b[p.i]
			p.i++
			switch e {
			case '"', '\\', '/':
				out = append(out, e)
			case 'n':
				out = append(out, '\n')
			case 't':
				out = append(out, '\t')
			case 'r':
				out = append(out, '\r')
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case 'u':
				if p.i+4 > len(p.b) {
					return "", false
				}
				n, err := strconv.ParseUint(string(p.b[p.i:p.i+4]), 16, 32)
				if err != nil {
					return "", false
				}
				p.i += 4
				out = append(out, string(rune(n))...)
			default:
				return "", false
			}
		default:
			out = append(out, c)
		}
	}
	return "", false
}

func (p *parser) value() (string, bool) {
	if p.eof() {
		return "", false
	}
	if p.b[p.i] == '"' {
		return p.str()
	}
	start := p.i
	for !p.eof() {
		c := p.b[p.i]
		if c == ',' || c == '}' || c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			break
		}
		if c == '{' || c == '[' || c == '"' {
			return "", false
		}
		p.i++
	}
	v := string(p.b[start:p.i])
	return v, v != ""
}
