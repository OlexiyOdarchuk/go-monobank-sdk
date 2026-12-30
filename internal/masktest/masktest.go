// Package masktest checks, in this module's tests, that a type shows the
// same masked view in logs and in fmt output, and that its JSON is not
// masked.
package masktest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
)

// marker is a part of every value a [Case] expects to be hidden.
const marker = "MARK"

// Case is a value whose every hidden field carries a marker of its own
// (MARK and the field's name), so that a failure names the field, and
// the only text it may print as. V is a struct or a named list, not a
// pointer to one.
type Case struct {
	V    any
	Want string
}

var verbs = []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"}

// Run checks every case: with every verb and with slog's text and JSON
// handlers, as a value and as a pointer, alone and nested in a struct, a
// slice and a map, and as a zero value.
func Run(t *testing.T, cases []Case) {
	t.Helper()
	run(t, cases, checkJSON)
}

// RunClients applies the same formatting checks to clients, which
// have no exported fields and hence no wire representation.
func RunClients(t *testing.T, cases []Case) {
	t.Helper()
	run(t, cases, func(t *testing.T, v any) {
		if b, err := json.Marshal(v); err != nil || string(b) != "{}" {
			t.Errorf("%T: expected empty JSON object", v)
		}
	})
}

func run(t *testing.T, cases []Case, checkJSON func(*testing.T, any)) {
	t.Helper()
	for i, c := range cases {
		t.Run(fmt.Sprintf("%d %T", i, c.V), func(t *testing.T) {
			for _, v := range []any{c.V, pointerTo(c.V)} {
				checkView(t, v, c.Want)
				checkNested(t, v, c.Want)
			}
			checkZero(t, c.V)
			checkJSON(t, c.V)
		})
	}
}

func checkView(t *testing.T, v any, want string) {
	t.Helper()
	for _, verb := range verbs {
		if got := fmt.Sprintf(verb, v); got != want {
			t.Errorf("%T %s:\n got %s\nwant %s", v, verb, got, want)
		}
	}
	lv, ok := v.(slog.LogValuer)
	if !ok {
		t.Errorf("%T has no LogValue", v)

		return
	}
	text, js := logged(v, false), logged(v, true)
	hidden(t, v, "slog text", text)
	hidden(t, v, "slog JSON", js)
	// Every attribute of the group reaches both handlers.
	var rec struct{ V map[string]any }
	if err := json.Unmarshal([]byte(js), &rec); err != nil {
		t.Fatalf("%T: %v in %s", v, err, js)
	}
	for _, a := range lv.LogValue().Resolve().Group() {
		if !strings.Contains(text, "v."+a.Key) {
			t.Errorf("%T: no %s in %s", v, a.Key, text)
		}
		if _, ok := rec.V[a.Key]; !ok {
			t.Errorf("%T: no %s in %s", v, a.Key, js)
		}
	}
}

// checkNested leaves the JSON handler out: it encodes a nested value by
// its JSON, which is not masked.
func checkNested(t *testing.T, v any, want string) {
	t.Helper()
	typ, val := reflect.TypeOf(v), reflect.ValueOf(v)
	slice := reflect.Append(reflect.MakeSlice(reflect.SliceOf(typ), 0, 1), val)
	dict := reflect.MakeMap(reflect.MapOf(reflect.TypeFor[string](), typ))
	dict.SetMapIndex(reflect.ValueOf("k"), val)
	outer := reflect.New(reflect.StructOf([]reflect.StructField{{Name: "V", Type: typ}}))
	outer.Elem().Field(0).Set(val)

	for _, n := range []any{
		struct{ V any }{v}, slice.Interface(), dict.Interface(), outer.Interface(), outer.Elem().Interface(),
	} {
		for _, verb := range verbs {
			out := fmt.Sprintf(verb, n)
			hidden(t, n, verb, out)
			if !strings.Contains(out, want) {
				t.Errorf("%T %s: no masked view in %s", n, verb, out)
			}
		}
		hidden(t, n, "slog text", logged(n, false))
	}
}

// checkZero checks that a zero value shows no mask and no flag, so that a
// missing field differs from a hidden one, and that its methods do not
// panic.
func checkZero(t *testing.T, v any) {
	t.Helper()
	zero := reflect.Zero(reflect.TypeOf(v)).Interface()
	// Called directly: fmt and slog recover from a panic of the method.
	if lv, ok := zero.(slog.LogValuer); ok {
		lv.LogValue()
	}
	out := fmt.Sprintf("%+v", zero)
	for _, s := range []string{"***", "true", "PANIC"} {
		if strings.Contains(out, s) {
			t.Errorf("zero %T shows %q: %s", v, s, out)
		}
	}
}

// checkJSON checks that JSON, the wire format, still has the hidden
// values, and that the type has no method of its own to change it.
func checkJSON(t *testing.T, v any) {
	t.Helper()
	if _, ok := v.(json.Marshaler); ok {
		t.Errorf("%T has MarshalJSON", v)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("%T: %v", v, err)
	}
	if s := string(b); !strings.Contains(s, marker) || strings.Contains(s, "***") {
		t.Errorf("%T: JSON is masked: %s", v, s)
	}
}

func hidden(t *testing.T, v any, how, out string) {
	t.Helper()
	if strings.Contains(out, marker) {
		t.Errorf("%T %s shows a hidden value: %s", v, how, out)
	}
}

func pointerTo(v any) any {
	p := reflect.New(reflect.TypeOf(v))
	p.Elem().Set(reflect.ValueOf(v))

	return p.Interface()
}

func logged(v any, asJSON bool) string {
	var buf bytes.Buffer
	var h slog.Handler = slog.NewTextHandler(&buf, nil)
	if asJSON {
		h = slog.NewJSONHandler(&buf, nil)
	}
	slog.New(h).Info("x", "v", v)

	return buf.String()
}
