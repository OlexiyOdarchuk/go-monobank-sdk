package relay

import (
	"errors"
	"fmt"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
)

// The state file is read as strictly as a filter, not with encoding/json,
// which lets a missing field be zero: a key without its scope would be one
// that receives everything. A field the writer always writes is required,
// null only for a time that is not set; "targets" and "slot", which it
// leaves out when empty, are not. Errors name the field and the entry's
// index, never what the file holds: an unknown name may be a piece of a
// value.

// parseState reads a state file's content.
func parseState(data []byte) (stateFile, error) {
	tree, err := readJSON(data)
	if err != nil {
		return stateFile{}, errors.New("it is not valid JSON, or has something after the object")
	}
	members, ok := tree.(jsonObject)
	if !ok {
		return stateFile{}, errors.New("it is not a JSON object")
	}
	// Another version may have other fields, so it is looked at first.
	if v, _, single := members.member("version"); single {
		if n, ok := eventjson.Int64(v); ok && n != stateVersion {
			return stateFile{}, fmt.Errorf("version %d is not %d", n, stateVersion)
		}
	}
	o := stateObject{members: members}
	o.check([]string{"version", "keys"}, "targets")
	st := stateFile{Version: int(readField(&o, "version", mustInteger, eventjson.Int64))}
	keys := readField(&o, "keys", mustList, readAs[[]any])
	targets := readField(&o, "targets", mustList, readAs[[]any])
	if o.err != nil {
		return stateFile{}, o.err
	}
	for i, v := range keys {
		sk, err := parseStateKey(v)
		if err != nil {
			return stateFile{}, fmt.Errorf("key %d: %w", i, err)
		}
		st.Keys = append(st.Keys, sk)
	}
	for i, v := range targets {
		t, err := parseStoredTarget(v)
		if err != nil {
			return stateFile{}, fmt.Errorf("target %d: %w", i, err)
		}
		st.Targets = append(st.Targets, t)
	}

	return st, nil
}

func parseStateKey(v any) (stateKey, error) {
	o, err := stateRow(v)
	if err != nil {
		return stateKey{}, err
	}
	o.check([]string{"id", "sha256", "name", "scope", "maxTargets", "expiresAt", "createdAt", "lastUsedAt"})
	sk := stateKey{
		ID:         readField(o, "id", mustString, readAs[string]),
		SHA256:     readField(o, "sha256", mustString, readAs[string]),
		Name:       readField(o, "name", mustString, readAs[string]),
		Scope:      readField(o, "scope", mustFilter, readFilter),
		MaxTargets: readField(o, "maxTargets", fmt.Sprintf("must be an integer from 1 to %d", maxKeyTargets), readMaxTargets),
		ExpiresAt:  readField(o, "expiresAt", mustExpiry, readExpiry),
		CreatedAt:  readField(o, "createdAt", mustInteger, eventjson.Int64),
		LastUsedAt: readField(o, "lastUsedAt", mustTime, readTime),
	}

	return sk, o.err
}

func parseStoredTarget(v any) (storedTarget, error) {
	o, err := stateRow(v)
	if err != nil {
		return storedTarget{}, err
	}
	o.check([]string{"id", "url", "filter", "owner", "paused", "createdAt", "lastSuccessAt", "failingSince"}, "slot")
	t := storedTarget{
		ID:            readField(o, "id", mustString, readAs[string]),
		URL:           readField(o, "url", mustString, readAs[string]),
		Filter:        readField(o, "filter", mustFilter, readFilter),
		Owner:         readField(o, "owner", mustString, readAs[string]),
		Slot:          readField(o, "slot", mustBool, readAs[bool]),
		Paused:        readField(o, "paused", mustBool, readAs[bool]),
		CreatedAt:     readField(o, "createdAt", mustInteger, eventjson.Int64),
		LastSuccessAt: readField(o, "lastSuccessAt", mustTime, readTime),
		FailingSince:  readField(o, "failingSince", mustTime, readTime),
	}

	return t, o.err
}

// stateObject is an object of the state file, with the first error met in
// it.
type stateObject struct {
	members jsonObject
	err     error
}

func stateRow(v any) (*stateObject, error) {
	members, ok := v.(jsonObject)
	if !ok {
		return nil, errors.New("it is not an object")
	}

	return &stateObject{members: members}, nil
}

// check requires each of the required names once, and lets an optional one
// be there once; no other name may be.
func (o *stateObject) check(required []string, optional ...string) {
	known := 0
	for i, name := range append(required, optional...) {
		_, found, single := o.members.member(name)
		switch {
		case !single:
			o.fail(name, "appears more than once")
		case found:
			known++
		case i < len(required):
			o.fail(name, "is missing")
		}
	}
	if o.err == nil && known != len(o.members) {
		o.err = errors.New("it has a field that this version does not know")
	}
}

func (o *stateObject) fail(name, why string) {
	if o.err == nil {
		o.err = fmt.Errorf("the field %q %s", name, why)
	}
}

const (
	mustString  = "must be a string"
	mustInteger = "must be an integer"
	mustTime    = "must be unix seconds or null"
	mustExpiry  = "must be unix seconds from 0, or null"
	mustBool    = "must be true or false"
	mustList    = "must be a list"
	mustFilter  = "is not a filter that this version reads"
)

// readField reads the field name with read. The zero value stands for one
// that is not there, which check has allowed or reported.
func readField[T any](o *stateObject, name, must string, read func(any) (T, bool)) T {
	var zero T
	v, found, _ := o.members.member(name)
	if !found {
		return zero
	}
	t, ok := read(v)
	if !ok {
		o.fail(name, must)

		return zero
	}

	return t
}

// readAs reads a value that readJSON has as a T already.
func readAs[T any](v any) (T, bool) {
	t, ok := v.(T)

	return t, ok
}

func readFilter(v any) (Filter, bool) {
	f, err := filterFrom(v)

	return f, err == nil
}

func readMaxTargets(v any) (int, bool) {
	n, ok := nonNegativeInt(v)
	if !ok || n < 1 || n > maxKeyTargets {
		return 0, false
	}

	return int(n), true
}

// readExpiry is [readTime] without the times before 1970. The first second
// of the year 1 is the zero [time.Time], which means a key that never expires.
func readExpiry(v any) (*int64, bool) {
	t, ok := readTime(v)

	return t, ok && (t == nil || *t >= 0)
}

// readTime reads unix seconds, nil for null.
func readTime(v any) (*int64, bool) {
	if v == nil {
		return nil, true
	}
	n, ok := eventjson.Int64(v)

	return &n, ok
}
