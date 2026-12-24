package relay

import (
	"strings"
	"time"
	"unicode/utf8"
)

// maxPullWait is the longest wait a pull may ask for, in seconds.
const maxPullWait = 25

// pullQuery is the query of a pull. Without "after" the cursor is zero.
type pullQuery struct {
	after cursor
	wait  time.Duration
}

// readPullQuery reads the query of a pull. It is
// application/x-www-form-urlencoded as WHATWG defines it, but a bad escape
// and bytes that are not UTF-8 are refused, not replaced. url.ParseQuery
// refuses a ";", an ordinary character here, and tells no bad escape from
// it. The errors come in one order, whatever the order of the parameters: an
// escape, then "after", then "wait".
func readPullQuery(raw string) (pullQuery, *apiError) {
	var after, wait []string
	for pair := range strings.SplitSeq(raw, "&") {
		name, value, _ := strings.Cut(pair, "=")
		name, okName := formDecode(name)
		value, okValue := formDecode(value)
		if !okName || !okValue {
			return pullQuery{}, badRequest("the query has a malformed escape")
		}
		switch name {
		case "after":
			after = append(after, value)
		case "wait":
			wait = append(wait, value)
		}
	}
	var q pullQuery
	var ok bool
	if len(after) > 0 {
		if q.after, ok = parseCursor(after[0]); !ok || len(after) > 1 {
			return pullQuery{}, badRequest(`the parameter "after" is not a cursor`)
		}
	}
	if len(wait) > 0 {
		if q.wait, ok = parseWait(wait[0]); !ok || len(wait) > 1 {
			return pullQuery{}, badRequest(`the parameter "wait" must be 0 to 25`)
		}
	}

	return q, nil
}

// parseWait reads one or two ASCII digits, 0 to maxPullWait.
func parseWait(s string) (time.Duration, bool) {
	if s == "" || len(s) > 2 {
		return 0, false
	}
	n := 0
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}

	return time.Duration(n) * time.Second, n <= maxPullWait
}

// formDecode decodes a name or a value of a query.
func formDecode(s string) (string, bool) {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '%':
			if i+2 >= len(s) {
				return "", false
			}
			high, okHigh := unhex(s[i+1])
			low, okLow := unhex(s[i+2])
			if !okHigh || !okLow {
				return "", false
			}
			out = append(out, high<<4|low)
			i += 2
		case '+':
			out = append(out, ' ')
		default:
			out = append(out, s[i])
		}
	}

	return string(out), utf8.Valid(out)
}

func unhex(c byte) (byte, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}
