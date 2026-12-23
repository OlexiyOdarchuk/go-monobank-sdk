package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// rawMember is one member of a request body's top-level object: the key
// unescaped, the value as its exact bytes.
type rawMember struct {
	key string
	raw []byte
}

// errBadBody is errCode BAD_REQUEST.
var errBadBody = errors.New("relay: bad request body")

// readBodyObject reads a request body that must be one JSON object, in a
// single pass of tokens, keeping each member's value as its exact bytes so
// a filter in it can be read by the filter's own strict reader. A key
// repeated at the top level, anything after the object, and a body that
// is not JSON are refused: encoding/json would let the last of two keys
// win.
func readBodyObject(data []byte) ([]rawMember, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("%w: the body must be a JSON object", errBadBody)
	}
	var members []rawMember
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("%w: the body is not valid JSON", errBadBody)
		}
		key, ok := tok.(string)
		if !ok {
			return nil, fmt.Errorf("%w: the body is not valid JSON", errBadBody)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, fmt.Errorf("%w: the body is not valid JSON", errBadBody)
		}
		for _, m := range members {
			if m.key == key {
				return nil, fmt.Errorf("%w: the body has a key more than once", errBadBody)
			}
		}
		members = append(members, rawMember{key: key, raw: raw})
	}
	if _, err := dec.Token(); err != nil { // the closing '}'
		return nil, fmt.Errorf("%w: the body is not valid JSON", errBadBody)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: the body has more than one JSON value", errBadBody)
	}

	return members, nil
}

// unknownField is the error of a member the endpoint does not take. The
// name is the sender's own text: quoted and kept short.
func unknownField(name string) error {
	r := []rune(name)
	if len(r) > 64 {
		r = r[:64]
	}

	return fmt.Errorf("%w: unknown field %q", errBadBody, string(r))
}

// keyFields are the members of a key request: POST and PATCH
// /relay/v1/keys. A nil field was not sent.
type keyFields struct {
	name       *string
	scope      *Filter
	maxTargets *int
	// expiresAt is set when the member was sent: to the zero time for
	// null.
	expiresAt *time.Time
}

// readKeyFields reads a key request body. Errors wrap errBadBody, or
// errBadFilter for the scope.
func readKeyFields(data []byte) (keyFields, error) {
	members, err := readBodyObject(data)
	if err != nil {
		return keyFields{}, err
	}
	var f keyFields
	for _, m := range members {
		switch m.key {
		case "name":
			v, err := readJSON(m.raw)
			s, ok := v.(string)
			if err != nil || !ok {
				return keyFields{}, fmt.Errorf("%w: the field \"name\" must be a string", errBadBody)
			}
			f.name = &s
		case "scope":
			scope, err := parseFilter(m.raw)
			if err != nil {
				return keyFields{}, err
			}
			f.scope = &scope
		case "maxTargets":
			v, err := readJSON(m.raw)
			n, ok := nonNegativeInt(v)
			if err != nil || !ok || n < 1 || n > maxKeyTargets {
				return keyFields{}, fmt.Errorf("%w: the field \"maxTargets\" must be an integer from 1 to %d",
					errBadBody, maxKeyTargets)
			}
			i := int(n)
			f.maxTargets = &i
		case "expiresAt":
			v, err := readJSON(m.raw)
			if err != nil {
				return keyFields{}, fmt.Errorf("%w: the field \"expiresAt\" must be unix seconds or null", errBadBody)
			}
			var t time.Time
			if v != nil {
				n, ok := nonNegativeInt(v)
				if !ok {
					return keyFields{}, fmt.Errorf("%w: the field \"expiresAt\" must be unix seconds or null", errBadBody)
				}
				t = time.Unix(n, 0)
			}
			f.expiresAt = &t
		default:
			return keyFields{}, unknownField(m.key)
		}
	}

	return f, nil
}
