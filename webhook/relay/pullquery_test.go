package relay

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	textEscape = "the query has a malformed escape"
	textAfter  = `the parameter "after" is not a cursor`
	textWait   = `the parameter "wait" must be 0 to 25`
)

func TestPullQueryAccepted(t *testing.T) {
	at3 := cursor{epoch: epoch1, seq: 3}
	for query, want := range map[string]pullQuery{
		"":                                 {},
		"&&":                               {},
		"wait=0":                           {},
		"wait=00":                          {},
		"wait=7":                           {wait: 7 * time.Second},
		"wait=07":                          {wait: 7 * time.Second},
		"wait=25":                          {wait: 25 * time.Second},
		"wait=%31%30":                      {wait: 10 * time.Second},
		"after=" + epoch1 + ".3":           {after: at3},
		"after=" + epoch1 + "%2E3&wait=1":  {after: at3, wait: time.Second},
		"wait=1&&after=" + epoch1 + ".3":   {after: at3, wait: time.Second},
		"%61fter=" + epoch1 + ".3":         {after: at3},
		"other=1&other=2&Wait=99&wait+=99": {},
		"=99&=":                            {},
		"x=1;after=" + epoch1 + ".3":       {},
		"x=;&y=a=b=%3d":                    {},
	} {
		got, aerr := readPullQuery(query)
		require.Nil(t, aerr, query)
		assert.Equal(t, want, got, query)
	}
}

func TestPullQueryRefused(t *testing.T) {
	for query, want := range map[string]string{
		"x=%":                              textEscape,
		"x=%2":                             textEscape,
		"x=%zz":                            textEscape,
		"x=%2g":                            textEscape,
		"%=1":                              textEscape,
		"x=%ff":                            textEscape,
		"x%ff=1":                           textEscape,
		"x=\xff":                           textEscape,
		"x=%D0&y=%96":                      textEscape,
		"after":                            textAfter,
		"after=":                           textAfter,
		"after=x":                          textAfter,
		"after=" + epoch1 + ".01":          textAfter,
		"after=" + epoch1 + ".+3":          textAfter,
		"after=" + epoch1 + ".%203":        textAfter,
		"after=" + epoch1 + ".%2B3":        textAfter,
		"after=" + epoch1 + ".3;wait=1":    textAfter,
		"after=" + epoch1 + ".3=":          textAfter,
		"after=" + epoch1 + ".3&%61fter=x": textAfter,
		"after=" + epoch1 + ".3&after=" + epoch1 + ".3": textAfter,
		"wait":            textWait,
		"wait=":           textWait,
		"wait=26":         textWait,
		"wait=99":         textWait,
		"wait=100":        textWait,
		"wait=007":        textWait,
		"wait=000":        textWait,
		"wait=-1":         textWait,
		"wait=+1":         textWait,
		"wait=%2B1":       textWait,
		"wait=1.":         textWait,
		"wait=1e":         textWait,
		"wait=%D9%A1":     textWait, // an Arabic-Indic digit
		"wait=1;x=2":      textWait,
		"wait=1&wait=1":   textWait,
		"wait=1&wait=":    textWait,
		"wait=1&%77ait=1": textWait,
	} {
		got, aerr := readPullQuery(query)
		require.NotNil(t, aerr, query)
		assert.Equal(t, apiError{status: http.StatusBadRequest, code: "BAD_REQUEST", text: want}, *aerr, query)
		assert.Zero(t, got, query)
	}
}

func TestFormDecode(t *testing.T) {
	got, ok := formDecode("a+b%20c%2Bd%2f;")
	assert.True(t, ok)
	assert.Equal(t, "a b c+d/;", got)
	// Every pair of bytes after a "%", against the standard library.
	for i := range 1 << 16 {
		s := string([]byte{'%', byte(i >> 8), byte(i)})
		want, err := url.QueryUnescape(s)
		got, ok := formDecode(s)
		if wantOK := err == nil && utf8.ValidString(want); ok != wantOK || (ok && got != want) {
			t.Fatalf("%q: %q, %v; want %q, %v", s, got, ok, want, wantOK)
		}
	}
}

// The order of the errors does not depend on the order of the parameters.
func TestPullQueryErrorOrder(t *testing.T) {
	for _, tt := range []struct {
		pairs [3]string
		want  string
	}{
		{[3]string{"wait=99", "after=x", "y=%zz"}, textEscape},
		{[3]string{"wait=99", "after=x", "y=%ff"}, textEscape},
		{[3]string{"wait=99", "after=x", "y=1"}, textAfter},
		{[3]string{"wait=99", "after=x", "after=x"}, textAfter},
		{[3]string{"wait=99", "wait=1", "y=1"}, textWait},
	} {
		for _, o := range [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
			query := tt.pairs[o[0]] + "&" + tt.pairs[o[1]] + "&" + tt.pairs[o[2]]
			_, aerr := readPullQuery(query)
			require.NotNil(t, aerr, query)
			assert.Equal(t, tt.want, aerr.text, query)
		}
	}
}

// wantPullQuery is the rules of the query on top of url.QueryUnescape,
// which decodes one name or value as the wire asks but for UTF-8.
func wantPullQuery(raw string) (q pullQuery, text string) {
	values := map[string][]string{}
	for pair := range strings.SplitSeq(raw, "&") {
		if pair == "" {
			continue
		}
		name, value, _ := strings.Cut(pair, "=")
		n, errName := url.QueryUnescape(name)
		v, errValue := url.QueryUnescape(value)
		if errName != nil || errValue != nil || !utf8.ValidString(n) || !utf8.ValidString(v) {
			return pullQuery{}, textEscape
		}
		values[n] = append(values[n], v)
	}
	if a := values["after"]; a != nil {
		c, ok := parseCursor(a[0])
		if !ok || len(a) > 1 {
			return pullQuery{}, textAfter
		}
		q.after = c
	}
	if w := values["wait"]; w != nil {
		at := -1
		for i := range 26 {
			two := string([]byte{byte('0' + i/10), byte('0' + i%10)})
			if w[0] == two || (i < 10 && w[0] == two[1:]) {
				at = i
			}
		}
		if at < 0 || len(w) > 1 {
			return pullQuery{}, textWait
		}
		q.wait = time.Duration(at) * time.Second
	}

	return q, ""
}

func FuzzReadPullQuery(f *testing.F) {
	for _, s := range []string{
		"", "after=" + epoch1 + ".3&wait=25", "wait=007", "wait=+1", "x=%ff", "a%zz", "wait=1;x=2",
		"after&wait", "%61fter=" + epoch1 + "%2e0&w%61it=%30", "wait=1&wait=2", "x=\xff",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		want, text := wantPullQuery(raw)
		got, aerr := readPullQuery(raw)
		switch {
		case aerr == nil && text != "":
			t.Fatalf("%q is accepted, want %q", raw, text)
		case aerr != nil && aerr.text != text:
			t.Fatalf("%q: %q, want %q", raw, aerr.text, text)
		case got != want:
			t.Fatalf("%q: %+v, want %+v", raw, got, want)
		}
	})
}
