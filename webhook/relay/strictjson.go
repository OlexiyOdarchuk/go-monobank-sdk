package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"unicode/utf8"
)

// The protocol reads JSON more strictly than encoding/json: a key may not
// appear twice (encoding/json keeps the last), names are matched exactly
// (encoding/json ignores case, even with DisallowUnknownFields), null is
// a value and not "unset", and 1e2, 100.0 and -0 are not integers. So
// filters and events are read token by token into this tree first and
// interpreted from it.
//
// A value in the tree is one of: jsonObject, []any, json.Number, string,
// bool, nil (JSON null).

// jsonObject keeps every member in the order it came, repeats included,
// so the reader can tell a repeated key from a single one.
type jsonObject []jsonMember

type jsonMember struct {
	key   string // unescaped, so "ho\u006cd" and "hold" are the same key
	value any
}

// maxJSONDepth bounds nesting so a hostile body cannot make the reader
// recurse without end. serde_json, which monobank-rs uses, stops at 128
// as well; a valid filter is three levels deep.
const maxJSONDepth = 128

var errNotJSON = errors.New("not valid JSON")

// readJSON reads data as exactly one JSON value. Invalid UTF-8, a lone
// surrogate escape and anything after the value other than whitespace
// are errors, as in serde_json; encoding/json would read the first two as
// U+FFFD.
func readJSON(data []byte) (any, error) {
	if !utf8.Valid(data) || hasLoneSurrogate(data) {
		return nil, errNotJSON
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := readValue(dec, 0)
	if err != nil {
		return nil, errNotJSON
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errNotJSON
	}

	return v, nil
}

// hasLoneSurrogate reports whether a string in data has a \u escape of a
// high surrogate (D800–DBFF) not followed by an escaped low one
// (DC00–DFFF), or a low one not preceded by a high one. Malformed JSON
// is left to the decoder.
func hasLoneSurrogate(data []byte) bool {
	inString := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if !inString {
			if c == '"' {
				inString = true
			}
			continue
		}
		switch c {
		case '"':
			inString = false
		case '\\':
			u, ok := escapedRune(data, i)
			if !ok {
				i++ // a one-character escape such as \" or \\

				continue
			}
			switch {
			case 0xDC00 <= u && u <= 0xDFFF:
				return true
			case 0xD800 <= u && u <= 0xDBFF:
				low, ok := escapedRune(data, i+6)
				if !ok || low < 0xDC00 || low > 0xDFFF {
					return true
				}
				i += 6
			}
			i += 5
		}
	}

	return false
}

// escapedRune reads a \uXXXX escape at data[i:].
func escapedRune(data []byte, i int) (rune, bool) {
	if i+6 > len(data) || data[i] != '\\' || data[i+1] != 'u' {
		return 0, false
	}
	u, err := strconv.ParseUint(string(data[i+2:i+6]), 16, 16)
	if err != nil {
		return 0, false
	}

	return rune(u), true
}

func readValue(dec *json.Decoder, depth int) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return tok, nil // json.Number, string, bool or nil
	}
	if depth >= maxJSONDepth {
		return nil, errNotJSON
	}
	switch delim {
	case '{':
		obj := jsonObject{}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyTok.(string)
			if !ok {
				return nil, errNotJSON
			}
			v, err := readValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			obj = append(obj, jsonMember{key: key, value: v})
		}
		if _, err := dec.Token(); err != nil { // the closing '}'
			return nil, err
		}

		return obj, nil
	case '[':
		arr := []any{}
		for dec.More() {
			v, err := readValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		if _, err := dec.Token(); err != nil { // the closing ']'
			return nil, err
		}

		return arr, nil
	default: // a closing delimiter where a value should be
		return nil, errNotJSON
	}
}

// hasRepeatedKey reports whether any object in v, at any depth, has a
// key more than once.
func hasRepeatedKey(v any) bool {
	switch v := v.(type) {
	case jsonObject:
		seen := make(map[string]struct{}, len(v))
		for _, m := range v {
			if _, ok := seen[m.key]; ok {
				return true
			}
			seen[m.key] = struct{}{}
			if hasRepeatedKey(m.value) {
				return true
			}
		}
	case []any:
		for _, e := range v {
			if hasRepeatedKey(e) {
				return true
			}
		}
	}

	return false
}

// member returns the value of key in obj. found is false when the key is
// absent; single is false when it appears more than once.
func (obj jsonObject) member(key string) (value any, found, single bool) {
	for _, m := range obj {
		if m.key != key {
			continue
		}
		if found {
			return nil, true, false
		}
		value, found = m.value, true
	}

	return value, found, true
}

// nonNegativeInt reads v as an int64 from 0 to math.MaxInt64, written
// without a sign, fraction or exponent.
func nonNegativeInt(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok || !allDigits(string(n)) {
		return 0, false
	}
	i, err := strconv.ParseInt(string(n), 10, 64)

	return i, err == nil
}

// smallInt reads v as an integer from 0 to limit, written without a sign,
// fraction or exponent. Codes on the wire fit 16 bits in monobank-rs.
func smallInt(v any, limit uint16) (uint16, bool) {
	n, ok := v.(json.Number)
	if !ok || !allDigits(string(n)) {
		return 0, false
	}
	u, err := strconv.ParseUint(string(n), 10, 16)
	if err != nil || u > uint64(limit) {
		return 0, false
	}

	return uint16(u), true
}

// signedInt reads v as an int64 written without a fraction or exponent.
// "-0" is refused: serde_json reads it as a float, so monobank-rs does
// not take it for an integer either.
func signedInt(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	s := string(n)
	digits := s
	if len(s) > 0 && s[0] == '-' {
		digits = s[1:]
	}
	if !allDigits(digits) || s == "-0" {
		return 0, false
	}
	i, err := strconv.ParseInt(s, 10, 64)

	return i, err == nil
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return true
}
