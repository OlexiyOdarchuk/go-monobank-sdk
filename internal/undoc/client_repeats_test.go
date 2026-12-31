package undoc_test

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withField is body with value at path, whose parts that are missing it makes:
// "a[].b" is b of the first row of a. With twice the field comes a second time,
// in upper case, and with a nil value it is not there. ok is false if a part of
// the path is something else.
func withField(body, path string, value any, twice bool) (out string, ok bool) {
	const mark = "~again"
	var root any
	if json.Unmarshal([]byte(body), &root) != nil {
		return "", false
	}
	var put func(v any, parts []string) (any, bool)
	put = func(v any, parts []string) (any, bool) {
		name, list := strings.CutSuffix(parts[0], "[]")
		if name == "" && list { // the answer is a list
			rows, _ := v.([]any)
			if len(rows) == 0 {
				return nil, false
			}
			row, ok := put(rows[0], parts[1:])
			rows[0] = row

			return rows, ok
		}
		if v == nil {
			v = map[string]any{}
		}
		fields, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		if len(parts) == 1 {
			delete(fields, name)
			if value != nil {
				fields[name] = value
			}
			if twice {
				fields[strings.ToUpper(name)+mark] = value
			}

			return fields, true
		}
		if !list {
			fields[name], ok = put(fields[name], parts[1:])

			return fields, ok
		}
		rows, ok := fields[name].([]any)
		if !ok && fields[name] != nil {
			return nil, false
		}
		if len(rows) == 0 {
			rows = []any{nil}
		}
		rows[0], ok = put(rows[0], parts[1:])
		fields[name] = rows

		return fields, ok
	}
	if root, ok = put(root, strings.Split(path, ".")); !ok {
		return "", false
	}
	b, _ := json.Marshal(root)

	return strings.ReplaceAll(string(b), mark+`"`, `"`), true
}

// fieldsOf are the paths of the fields of body, and their values.
func fieldsOf(body string) (paths []string, values map[string]any) {
	var root any
	_ = json.Unmarshal([]byte(body), &root)
	values = map[string]any{}
	var walk func(v any, at string)
	walk = func(v any, at string) {
		switch v := v.(type) {
		case []any:
			if len(v) > 0 {
				walk(v[0], at+"[]")
			}
		case map[string]any:
			for name, value := range v {
				path := strings.TrimPrefix(at+"."+name, ".")
				paths = append(paths, path)
				values[path] = value
				walk(value, path)
			}
		}
	}
	walk(root, "")

	return paths, values
}

// A field that changes what a call gives is one that the SDK reads, and one that
// comes twice is an error then: every documented field of every answer, and
// every one of the good answers, at any depth.
func TestClientCalls_RepeatedField(t *testing.T) {
	if testing.Short() {
		t.Skip("calls every method for each field of the answers")
	}
	raw, err := os.ReadFile("../../testdata/undocumented/answers.json")
	require.NoError(t, err)
	var documented map[string][]string
	require.NoError(t, json.Unmarshal(raw, &documented))
	csr := certificateRequest(t)
	good := func(body string) string { return enumValue.ReplaceAllString(body, "$1") }
	whole := callAll(t, csr, false, func(_ int, body string, status int) (int, string) { return status, good(body) })

	paths, values := map[string][]string{}, map[string]map[string]any{}
	most := 0
	for name, got := range whole {
		body := good(goodBody(name, got.where))
		if body == "" {
			continue
		}
		own, came := fieldsOf(body)
		own = append(own, documented[got.where]...)
		slices.Sort(own)
		paths[name], values[name] = slices.Compact(own), came
		most = max(most, len(paths[name]))
	}
	differs := func(a, b outcome) bool { return a.err != b.err || !reflect.DeepEqual(a.results, b.results) }

	probes := []any{nil, "x7", "2026-01-03", "2026-01-03T00:00:00Z", 7, true, []any{"x7"}, map[string]any{"x7": "x7"}}
	read := map[string]int{}
	for n := range most {
		skip := map[string]bool{}
		for name := range whole {
			skip[name] = n >= len(paths[name])
		}
		// ask calls every method with value in the nth field of its answer, or, for
		// own, with the value that the good answer has there, if any.
		ask := func(value any, own, twice bool) map[string]outcome {
			return callWithEach(t, csr, false, skip, &answerer{
				answer: func(_ int, body string, status int) (int, string) { return status, good(body) },
				change: func(name, body string) string {
					path, v := paths[name][n], value
					if came := values[name][path]; own && came != nil {
						v = came
					}
					if out, ok := withField(body, path, v, twice); ok {
						return out
					}

					return body
				},
			})
		}
		reads := map[string]bool{}
		for _, probe := range probes {
			for name, got := range ask(probe, false, false) {
				if differs(got, whole[name]) {
					reads[name] = true
				}
			}
		}
		for _, own := range []bool{true, false} {
			for name, got := range ask("x7", own, true) {
				if !reads[name] {
					continue
				}
				read[name]++
				assert.Contains(t, got.err, "is repeated", "%s, %s", name, paths[name][n])
			}
		}
	}
	for name := range paths {
		assert.NotZero(t, read[name], "%s reads something", name)
	}
}
