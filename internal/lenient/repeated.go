package lenient

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
)

// RepeatedError says that a field came twice in one object, so which value the
// API means is not known. It is the path of the field.
type RepeatedError string

func (e RepeatedError) Error() string { return fmt.Sprintf("field %q is repeated", string(e)) }

// UnusableAnswer marks the error for laravelmonobank, as package
// jsonfield does with its own.
func (RepeatedError) UnusableAnswer() {}

// Unmarshal is [jsonfield.Unmarshal] for an answer of the bank: a field of out
// that is repeated is a [RepeatedError], see [Repeated], and out then has the
// others, as after any other error.
func Unmarshal(data []byte, out any) error { return unmarshal(data, out, Repeated(data, out)) }

// UnmarshalRow is [Unmarshal] for a row of a list, see [RepeatedInRow].
func UnmarshalRow(data []byte, out any) error {
	return unmarshal(data, out, RepeatedInRow(data, out))
}

func unmarshal(data []byte, out any, err error) error {
	if err != nil {
		Fill(data, out)

		return err
	}

	return jsonfield.Unmarshal(data, out)
}

// Fill decodes into out what can be read of data, without the fields that are
// repeated.
func Fill(data []byte, out any) {
	_ = json.Unmarshal(Once(data, out), out)
}

// Once returns data without the fields of out that are repeated.
func Once(data []byte, out any) []byte {
	if !mayRepeat(data) || !json.Valid(data) {
		return data
	}

	return new(repeats).clean(data, reflect.TypeOf(out), nil)
}

// Repeated returns a [RepeatedError] if an object of body, JSON that
// decodes into out, a pointer, has a field of out twice, in any letter case as
// encoding/json reads it. The fields of a [Failure] at the top count too. A
// repeated key that nothing is read from is no error. The lists at the paths
// lists, such as "cancelList", are not looked into, and neither is a type with
// the method ChecksRepeats: the caller or the type checks the rows one by one.
func Repeated(body []byte, out any, lists ...string) error {
	return RepeatedAs(body, reflect.TypeOf(out), lists...)
}

// RepeatedAs is [Repeated] for a type.
func RepeatedAs(body []byte, t reflect.Type, lists ...string) error {
	return repeats{lists: lists}.in(body, t)
}

// RepeatedInRow is [Repeated] for a row of a list. An error code that out does
// not have is a field like any other there.
func RepeatedInRow(row []byte, out any) error {
	return repeats{row: true}.in(row, reflect.TypeOf(out))
}

func (r repeats) in(body []byte, t reflect.Type) error {
	if !mayRepeat(body) || !json.Valid(body) {
		return nil
	}
	r.clean(body, t, nil)
	if r.found == "" {
		return nil
	}

	return RepeatedError(r.found)
}

// repeats looks for the fields that are repeated. found is the first.
type repeats struct {
	found string
	lists []string
	row   bool // the data is a row and not a whole answer
}

// clean returns data, which a t is decoded from, without them.
func (r *repeats) clean(data json.RawMessage, t reflect.Type, path []string) json.RawMessage {
	t = readAs(t)
	switch {
	case t == nil:
	case startsWith(data, '{') && t.Kind() == reflect.Struct:
		type member struct {
			name string
			json []byte
		}
		var members []member
		times := map[string]int{}
		each(data, func(key string, value json.RawMessage) {
			f, known := field(t, key)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if !known && len(path) == 0 && !r.row {
				name = failureName(key)
			}
			if name != "" {
				where := append(path, name)
				if times[name]++; times[name] == 2 && r.found == "" {
					r.found = at(where)
				}
				if known {
					value = r.clean(value, f.Type, where)
				}
			}
			quoted, _ := json.Marshal(key)
			members = append(members, member{name, bytes.Join([][]byte{quoted, value}, []byte{':'})})
		})
		var once []json.RawMessage
		for _, m := range members {
			if m.name == "" || times[m.name] == 1 {
				once = append(once, m.json)
			}
		}

		return join('{', '}', once...)
	case startsWith(data, '[') && t.Kind() == reflect.Slice:
		for _, list := range r.lists {
			if list == at(path) {
				return data
			}
		}
		var elems []json.RawMessage
		each(data, func(_ string, value json.RawMessage) {
			elems = append(elems, r.clean(value, t.Elem(), append(path, "[]")))
		})

		return join('[', ']', elems...)
	}

	return data
}

// readAs is the type that has the names of what t reads: a type with its own
// decoder may say so, as for the reports of undocumented behaviour. nil stands
// for a type that checks for repeated fields itself.
func readAs(t reflect.Type) reflect.Type {
	for {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		switch v := reflect.New(t).Interface().(type) {
		case interface{ ChecksRepeats() }:
			return nil
		case interface{ ReadsAs() reflect.Type }:
			t = v.ReadsAs()
		default:
			return t
		}
	}
}

// failureName is the name of the field of a [Failure] that encoding/json reads
// key into, "" if none.
func failureName(key string) string {
	for _, name := range [...]string{"errCode", "errorCode", "errorDescription"} {
		if strings.EqualFold(name, key) {
			return name
		}
	}

	return ""
}

// maxCompared is the number of keys of one object up to which each is compared
// with those before it.
const maxCompared = 64

// mayRepeat reports whether an object of data may have a key twice, in any
// letter case. It is one cheap pass, so that an answer without such a key, which
// is nearly every one, costs hardly more than its decoding. For a key that is
// not plain ASCII, and for a very large object, it says true without looking.
// What it says of data that is no JSON means nothing.
func mayRepeat(data []byte) bool {
	// keys are those of the open objects, and open has for each open object the
	// index of its first one, for a list -1.
	var keysBuf [2 * maxCompared][]byte
	var openBuf [16]int
	keys, open := keysBuf[:0], openBuf[:0]
	for i := 0; i < len(data); i++ {
		if len(open) > maxDepth {
			return false // it cannot be decoded either
		}
		switch data[i] {
		case '{':
			open = append(open, len(keys))
		case '[':
			open = append(open, -1)
		case '}', ']':
			if len(open) == 0 {
				return false
			}
			if first := open[len(open)-1]; first >= 0 {
				keys = keys[:first]
			}
			open = open[:len(open)-1]
		case '"':
			from, plain := i+1, true
			for i++; i < len(data) && data[i] != '"'; i++ {
				if data[i] == '\\' {
					i++
					plain = false
				} else if data[i] >= 0x80 {
					plain = false
				}
			}
			next := i + 1
			for next < len(data) && (data[next] == ' ' || data[next] == '\n' || data[next] == '\t' || data[next] == '\r') {
				next++
			}
			if next >= len(data) || data[next] != ':' || len(open) == 0 || open[len(open)-1] < 0 {
				continue // a value
			}
			key, before := data[from:i], keys[open[len(open)-1]:]
			if !plain || len(before) == maxCompared {
				return true
			}
			for _, other := range before {
				if len(other) == len(key) && sameLetters(other, key) {
					return true
				}
			}
			keys = append(keys, key)
		}
	}

	return false
}

// sameLetters compares two keys of one length without regard to case. It may
// also take two other characters for the same.
func sameLetters(a, b []byte) bool {
	for i := range a {
		if a[i]|0x20 != b[i]|0x20 {
			return false
		}
	}

	return true
}
