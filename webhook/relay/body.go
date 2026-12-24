package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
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

// maxQuotedName is how much of an unknown field's name an error quotes,
// in characters.
const maxQuotedName = 64

// unknownField is the error of a member the endpoint does not take.
func unknownField(name string) error {
	return fmt.Errorf("%w: unknown field %s", errBadBody, quoteName(name))
}

// quoteName quotes the name of an unknown field for an error text. The
// name is the sender's own text, so it is kept short, and it is written
// as a JSON string, as monobank-rs does in body errors (BAD_REQUEST): %q
// has escapes JSON does not have, such as \x01.
//
// encoding/json escapes the characters below U+0020, U+2028 and U+2029 but
// leaves DEL and the C1 controls (U+0080 to U+009F, NEL among them) as they
// are. They are valid in a JSON string, but a terminal or a log viewer may
// act on them, so they are written as \u007f, \u0080 ... \u009f too (lowercase
// hex, four digits): the text stays unambiguous and on one line.
func quoteName(name string) string {
	if r := []rune(name); len(r) > maxQuotedName {
		name = string(r[:maxQuotedName])
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // "<" in a name stays "<"
	_ = enc.Encode(name)     // a string always encodes, and a Builder takes every write
	quoted := strings.TrimSuffix(b.String(), "\n")
	if !strings.ContainsFunc(quoted, isDELOrC1) {
		return quoted
	}
	// What the encoder wrote is valid UTF-8 and holds no backslash
	// sequence that makes such a character, so each one found is the
	// name's own.
	var out strings.Builder
	for _, r := range quoted {
		if isDELOrC1(r) {
			fmt.Fprintf(&out, `\u%04x`, r)
		} else {
			out.WriteRune(r)
		}
	}

	return out.String()
}

// isDELOrC1 reports whether r is DEL (U+007F) or a C1 control (U+0080 to
// U+009F).
func isDELOrC1(r rune) bool {
	return r == 0x7f || (r >= 0x80 && r <= 0x9f)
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
