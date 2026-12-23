package undoc

import (
	"bytes"
	"encoding/json"
	"strconv"
	"unicode/utf8"
)

// The text of webhook.Unparsed's issue link. It keeps the form it was
// released with: a stream of the body's tokens with each value replaced
// by its type, keys shown in the body's own spelling when they are names
// of the SDK, and the top-level "type" kept when it is a known one. The
// report's JSON is written by shape instead.

// LegacyShape renders body with every value replaced by its JSON type
// (string, number, boolean, null), at most limit bytes of it; cut says
// it was longer. A key is kept when names has it, else it is "?". The
// value of the top-level "type" is kept when it is one of typeValues,
// written as the entry of typeValues. The output is ASCII. isJSON is
// false, and shape empty, when body is not JSON the standard decoder
// reads.
func LegacyShape(body []byte, names Names, typeValues []string, limit int) (shape []byte, isJSON, cut bool) {
	if !json.Valid(body) {
		return nil, false, false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	w := legacyWriter{names: names, typeValues: typeValues}
	for len(w.b) <= limit {
		tok, err := dec.Token()
		if isEOF(err) {
			return w.b, true, false
		}
		if err != nil {
			// json.Valid said otherwise; show what was rendered.
			return w.b, true, true
		}
		w.token(tok)
	}

	return w.b[:limit], true, true
}

// legacyLevel is an open object or array.
type legacyLevel struct {
	object bool
	// key is true when the next token of an object is a key.
	key   bool
	first bool
}

type legacyWriter struct {
	b          []byte
	stack      []legacyLevel
	names      Names
	typeValues []string
	// keyType is true when the next value is that of the top-level "type".
	keyType bool
}

func (w *legacyWriter) token(tok json.Token) {
	if d, ok := tok.(json.Delim); ok && (d == '}' || d == ']') {
		w.b = append(w.b, byte(d))
		w.stack = w.stack[:len(w.stack)-1]
		w.done()

		return
	}
	var top *legacyLevel
	if n := len(w.stack); n > 0 {
		top = &w.stack[n-1]
	}
	if top != nil && top.object && top.key {
		k, _ := tok.(string)
		w.key(top, k)

		return
	}
	if top != nil && !top.object {
		w.comma(top)
	}
	keepType := w.keyType
	w.keyType = false
	if d, ok := tok.(json.Delim); ok {
		w.b = append(w.b, byte(d))
		w.stack = append(w.stack, legacyLevel{object: d == '{', key: d == '{', first: true})

		return
	}
	w.value(tok, keepType)
	w.done()
}

// value writes the JSON type of a scalar token, or the known value of
// the top-level "type".
func (w *legacyWriter) value(tok json.Token, keepType bool) {
	switch v := tok.(type) {
	case string:
		if i := index(w.typeValues, v); keepType && i >= 0 {
			w.b = strconv.AppendQuote(w.b, w.typeValues[i])
		} else {
			w.b = append(w.b, "string"...)
		}
	case json.Number:
		w.b = append(w.b, "number"...)
	case bool:
		w.b = append(w.b, "boolean"...)
	default:
		w.b = append(w.b, "null"...)
	}
}

func (w *legacyWriter) key(top *legacyLevel, k string) {
	w.comma(top)
	top.key = false
	w.keyType = len(w.stack) == 1 && k == "type"
	if !w.names.Has(k) {
		k = unknownSeg
	}
	w.b = strconv.AppendQuote(w.b, k)
	w.b = append(w.b, ':')
}

func (w *legacyWriter) comma(top *legacyLevel) {
	if !top.first {
		w.b = append(w.b, ',')
	}
	top.first = false
}

// done ends a value: in an object, a key comes next.
func (w *legacyWriter) done() {
	if n := len(w.stack); n > 0 && w.stack[n-1].object {
		w.stack[n-1].key = true
	}
}

// CutString cuts s to n bytes at a rune boundary, marking the cut.
func CutString(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}

	return s[:n] + "..."
}
