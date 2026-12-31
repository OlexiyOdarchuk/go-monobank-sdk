package lenient

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

// RepeatedError says that a field came twice in one object, so which value the
// API means is not known. It is the path of the field.
type RepeatedError string

func (e RepeatedError) Error() string { return fmt.Sprintf("field %q is repeated", string(e)) }

// UnusableAnswer marks the error for laravelmonobank, as package
// jsonfield does with its own.
func (RepeatedError) UnusableAnswer() {}

// Repeated returns a [RepeatedError] if an object of body, valid JSON that
// decodes into out, a pointer, has a field of out twice, in any letter case as
// encoding/json reads it. The fields of a [Failure] at the top count too. A
// repeated key that nothing is read from is no error.
func Repeated(body []byte, out any) error {
	if path := repeated(body, reflect.TypeOf(out), nil); path != "" {
		return RepeatedError(path)
	}

	return nil
}

func repeated(data json.RawMessage, t reflect.Type, path []string) (found string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case startsWith(data, '{') && t.Kind() == reflect.Struct:
		seen := map[string]bool{}
		each(data, func(key string, value json.RawMessage) {
			if found != "" {
				return
			}
			f, known := field(t, key)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if !known && len(path) == 0 {
				name = failureName(key)
			}
			if name == "" {
				return
			}
			where := append(path, name)
			if seen[name] {
				found = at(where)
			} else if seen[name] = true; known {
				found = repeated(value, f.Type, where)
			}
		})
	case startsWith(data, '[') && t.Kind() == reflect.Slice:
		each(data, func(_ string, value json.RawMessage) {
			if found == "" {
				found = repeated(value, t.Elem(), append(path, "[]"))
			}
		})
	}

	return found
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
