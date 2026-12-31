// Package eventjson reads the keys of a webhook body that the SDK looks at
// itself, as monobank-rs reads them: the few keys of a personal webhook that
// the relay's filters and the handler's age check use, the payment of a
// corp-api webhook and the request for its access token (package business),
// and the request id of a monoKEP callback (package corporate).
//
// The body is checked against the JSON grammar of RFC 8259 and nothing
// more: a value nobody reads (another key's value, anything below the
// third level of objects, any array) may hold invalid UTF-8, a lone UTF-16
// surrogate escape, a number no reader could hold or any depth of nesting,
// and the keys that are read are still read. Within what is read, a string
// that is not valid Unicode is not a string, and a number is kept as its
// text, for the caller to convert. A body that breaks the grammar is not
// read at all.
//
// The relay's filter JSON is read by a stricter reader in webhook/relay.
package eventjson

import (
	"encoding/json"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

// maxReadDepth is how many levels of objects are read into the tree: the
// body, data and data.statementItem of a personal webhook; the body, payment
// and payment.ultimateDebit of a corp-api one. Deeper values are only
// checked against the grammar.
const maxReadDepth = 3

// Object is a JSON object as read: every member in order, repeats
// included, so a repeated key can be told from a single one.
type Object []Member

// Member is one key of an Object. Key is unescaped; a key that is not
// valid Unicode is read with U+FFFD in place of the bad part, so it can
// never equal a key the caller looks for.
type Member struct {
	Key   string
	Value any
}

// Skipped stands for a value that was checked against the grammar but
// not read: an array, an object deeper than three levels, or a string
// that is not valid Unicode.
type Skipped struct{}

// Read reads body. A value in the result is one of: Object, json.Number,
// string, bool, nil (JSON null), Skipped. ok is false when body is not
// one JSON value with nothing but whitespace after it.
func Read(body []byte) (v any, ok bool) {
	s := scanner{b: body}
	v, ok = s.value(1)
	if !ok {
		return nil, false
	}
	s.space()

	return v, s.i == len(s.b)
}

// Member returns the value of key in o. found is false when the key is
// absent; single is false when it appears more than once.
func (o Object) Member(key string) (value any, found, single bool) {
	n := 0
	for _, m := range o {
		if m.Key == key {
			value = m.Value
			n++
		}
	}

	return value, n > 0, n <= 1
}

// Once returns the value of key in v when v is an Object that has the key
// exactly once, and nil otherwise (nil is also JSON null).
func Once(v any, key string) any {
	o, _ := v.(Object)
	value, found, single := o.Member(key)
	if !found || !single {
		return nil
	}

	return value
}

// IsStatementItem reports whether root has a single "type" that is the
// string "StatementItem".
func IsStatementItem(root any) bool {
	o, _ := root.(Object)
	typ, _, single := o.Member("type")
	name, isString := typ.(string)

	return single && isString && name == "StatementItem"
}

// Account reads data.account of root: ok is false when "data" or
// "account" is missing or repeated in its object, or the account is not
// a string (a string that is not valid Unicode is not one). The relay's
// account rule and the webhook handler's Accounts take the account this
// way, after IsStatementItem.
func Account(root any) (account string, ok bool) {
	account, ok = Once(Once(root, "data"), "account").(string)

	return account, ok
}

// Int64 reads v as an integer that fits int64, written without a
// fraction or exponent; "-0" is not one (serde_json reads it as a float).
func Int64(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	s := string(n)
	if s == "-0" {
		return 0, false
	}
	for i := range len(s) {
		if c := s[i]; (c < '0' || c > '9') && !(i == 0 && c == '-') {
			return 0, false
		}
	}
	i, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}

	return i, true
}

type scanner struct {
	b []byte
	i int
}

func (s *scanner) space() {
	for s.i < len(s.b) {
		switch s.b[s.i] {
		case ' ', '\t', '\n', '\r':
			s.i++
		default:
			return
		}
	}
}

func (s *scanner) peek() byte {
	if s.i < len(s.b) {
		return s.b[s.i]
	}

	return 0
}

// value reads one value; depth is the level an object here would have.
func (s *scanner) value(depth int) (any, bool) {
	s.space()
	switch c := s.peek(); {
	case c == '{' && depth <= maxReadDepth:
		return s.object(depth)
	case c == '{' || c == '[':
		return Skipped{}, s.skip()
	case c == '"':
		str, valid, ok := s.str()
		if !ok {
			return nil, false
		}
		if !valid {
			return Skipped{}, true
		}

		return str, true
	case c == 't':
		return true, s.literal("true")
	case c == 'f':
		return false, s.literal("false")
	case c == 'n':
		return nil, s.literal("null")
	default:
		start := s.i
		if !s.number() {
			return nil, false
		}

		return json.Number(s.b[start:s.i]), true
	}
}

func (s *scanner) object(depth int) (any, bool) {
	s.i++ // {
	obj := Object{}
	s.space()
	if s.peek() == '}' {
		s.i++

		return obj, true
	}
	for {
		s.space()
		if s.peek() != '"' {
			return nil, false
		}
		key, _, ok := s.str()
		if !ok {
			return nil, false
		}
		s.space()
		if s.peek() != ':' {
			return nil, false
		}
		s.i++
		v, ok := s.value(depth + 1)
		if !ok {
			return nil, false
		}
		obj = append(obj, Member{Key: key, Value: v})
		s.space()
		switch s.peek() {
		case ',':
			s.i++
		case '}':
			s.i++

			return obj, true
		default:
			return nil, false
		}
	}
}

// skip checks one object or array against the grammar without reading
// it, with a stack on the heap, so no depth makes it fail.
func (s *scanner) skip() bool {
	var stack []byte // '{' or '['
	for {
		// A value is expected here.
		s.space()
		switch c := s.peek(); c {
		case '{', '[':
			s.i++
			s.space()
			if (c == '{' && s.peek() == '}') || (c == '[' && s.peek() == ']') {
				s.i++

				break
			}
			stack = append(stack, c)
			if c == '{' && !s.key() {
				return false
			}

			continue
		case '"':
			if _, _, ok := s.str(); !ok {
				return false
			}
		case 't':
			if !s.literal("true") {
				return false
			}
		case 'f':
			if !s.literal("false") {
				return false
			}
		case 'n':
			if !s.literal("null") {
				return false
			}
		default:
			if !s.number() {
				return false
			}
		}
		// After a value: close containers, or go on to the next value.
		for {
			if len(stack) == 0 {
				return true
			}
			s.space()
			top := stack[len(stack)-1]
			c := s.peek()
			if c == ',' {
				s.i++
				if top == '{' && !s.key() {
					return false
				}

				break
			}
			if (top == '{' && c == '}') || (top == '[' && c == ']') {
				s.i++
				stack = stack[:len(stack)-1]

				continue
			}

			return false
		}
	}
}

// key reads a member's key and its colon.
func (s *scanner) key() bool {
	s.space()
	if s.peek() != '"' {
		return false
	}
	if _, _, ok := s.str(); !ok {
		return false
	}
	s.space()
	if s.peek() != ':' {
		return false
	}
	s.i++

	return true
}

func (s *scanner) literal(word string) bool {
	if len(s.b)-s.i < len(word) || string(s.b[s.i:s.i+len(word)]) != word {
		return false
	}
	s.i += len(word)

	return true
}

// number checks a number against the grammar:
// -? (0 | [1-9][0-9]*) (. [0-9]+)? ([eE] [+-]? [0-9]+)?
func (s *scanner) number() bool {
	if s.peek() == '-' {
		s.i++
	}
	switch c := s.peek(); {
	case c == '0':
		s.i++
	case c >= '1' && c <= '9':
		s.digits()
	default:
		return false
	}
	if s.peek() == '.' {
		s.i++
		if !s.digits() {
			return false
		}
	}
	if c := s.peek(); c == 'e' || c == 'E' {
		s.i++
		if c := s.peek(); c == '+' || c == '-' {
			s.i++
		}
		if !s.digits() {
			return false
		}
	}

	return true
}

func (s *scanner) digits() bool {
	start := s.i
	for s.i < len(s.b) && s.b[s.i] >= '0' && s.b[s.i] <= '9' {
		s.i++
	}

	return s.i > start
}

// str reads a string. ok is false when it breaks the grammar (a control
// character, a bad escape, no closing quote). valid is false when it is
// not valid Unicode: invalid UTF-8, or a \u escape of half a surrogate
// pair; out then has U+FFFD in place of the bad parts.
func (s *scanner) str() (out string, valid, ok bool) {
	s.i++ // "
	buf := make([]byte, 0, 16)
	valid = true
	for {
		if s.i >= len(s.b) {
			return "", false, false
		}
		c := s.b[s.i]
		switch {
		case c == '"':
			s.i++

			return string(buf), valid, true
		case c < 0x20:
			return "", false, false
		case c == '\\':
			r, good, ok := s.escape()
			if !ok {
				return "", false, false
			}
			valid = valid && good
			buf = utf8.AppendRune(buf, r)
		case c < utf8.RuneSelf:
			buf = append(buf, c)
			s.i++
		default:
			r, size := utf8.DecodeRune(s.b[s.i:])
			if r == utf8.RuneError && size == 1 {
				valid = false
			}
			buf = utf8.AppendRune(buf, r)
			s.i += size
		}
	}
}

// escape reads the escape at s.i. good is false for a lone surrogate.
func (s *scanner) escape() (r rune, good, ok bool) {
	if s.i+1 >= len(s.b) {
		return 0, false, false
	}
	c := s.b[s.i+1]
	s.i += 2
	switch c {
	case '"', '\\', '/':
		return rune(c), true, true
	case 'b':
		return '\b', true, true
	case 'f':
		return '\f', true, true
	case 'n':
		return '\n', true, true
	case 'r':
		return '\r', true, true
	case 't':
		return '\t', true, true
	case 'u':
	default:
		return 0, false, false
	}
	hi, ok := s.hex4()
	if !ok {
		return 0, false, false
	}
	if !utf16.IsSurrogate(hi) {
		return hi, true, true
	}
	if hi < 0xDC00 && s.i+1 < len(s.b) && s.b[s.i] == '\\' && s.b[s.i+1] == 'u' {
		save := s.i
		s.i += 2
		lo, ok := s.hex4()
		if !ok {
			return 0, false, false
		}
		if lo >= 0xDC00 && lo <= 0xDFFF {
			return utf16.DecodeRune(hi, lo), true, true
		}
		// Not its pair: the next escape is read on its own.
		s.i = save
	}

	return utf8.RuneError, false, true
}

func (s *scanner) hex4() (rune, bool) {
	if len(s.b)-s.i < 4 {
		return 0, false
	}
	var r rune
	for _, c := range s.b[s.i : s.i+4] {
		r <<= 4
		switch {
		case c >= '0' && c <= '9':
			r |= rune(c - '0')
		case c >= 'a' && c <= 'f':
			r |= rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			r |= rune(c-'A') + 10
		default:
			return 0, false
		}
	}
	s.i += 4

	return r, true
}
