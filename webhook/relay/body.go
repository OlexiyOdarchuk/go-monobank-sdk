package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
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
// encoding/json escapes the quote, the backslash, the characters below
// U+0020, U+2028 and U+2029, and writes a byte that is not UTF-8 as \ufffd;
// it leaves the rest as they are. The characters that are not drawn as
// themselves, such as DEL, the C1 controls, zero-width characters and
// bidirectional controls, are valid in a JSON string, but they change how
// the text reads or where a line ends. Every one that banktext.IsHidden
// names, the set that the text of a bank error is escaped by, is therefore
// written as a JSON escape too: \uXXXX, lowercase hex, four digits, and a
// character above U+FFFF as a surrogate pair (U+E0001 is \udb40\udc01).
// The text stays valid JSON, unambiguous and on one line.
func quoteName(name string) string {
	if r := []rune(name); len(r) > maxQuotedName {
		name = string(r[:maxQuotedName])
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // "<" in a name stays "<"
	_ = enc.Encode(name)     // a string always encodes, and a Builder takes every write
	quoted := strings.TrimSuffix(b.String(), "\n")

	// What the encoder wrote is valid UTF-8, and every backslash sequence
	// in it is ASCII, so a character of the set found in it is the name's
	// own, still raw.
	var out strings.Builder
	for _, r := range quoted {
		if !banktext.IsHidden(r) {
			out.WriteRune(r)

			continue
		}
		if r > 0xffff {
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&out, `\u%04x\u%04x`, hi, lo)
		} else {
			fmt.Fprintf(&out, `\u%04x`, r)
		}
	}

	return out.String()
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
