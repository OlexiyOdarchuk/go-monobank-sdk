package reqtext

import (
	"encoding/json"
	"errors"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	bad   = "Kod-\xca\xee\xe4" // "Код" in windows-1251
	mark  = "Kod-"
	valid = "Київ \ufffd <&> \u2028 \\ufffd"
)

var errRefused = errors.New("shop: invalid request")

type line struct {
	Name string `json:"name"`
}

type embedded struct{ Note string }

type textKey string

// codedKey is a key that encoding/json writes as it is, since it is a string.
type codedKey string

func (codedKey) MarshalText() ([]byte, error) { return []byte("a"), nil }

// digit is a byte with an encoder: a list of them is no base64.
type digit byte

func (d digit) MarshalText() ([]byte, error) { return []byte{byte(d)}, nil }

// own has an encoder of its own.
type own []byte

func (o own) MarshalJSON() ([]byte, error) { return o, nil }

// ownPointer has one on the pointer.
type ownPointer struct{ raw string }

func (o *ownPointer) MarshalJSON() ([]byte, error) { return []byte(o.raw), nil }

// ownText is written as a string.
type ownText struct{ s string }

func (o ownText) MarshalText() ([]byte, error) { return []byte(o.s), nil }

// once writes bad text the first time only.
type once struct{ n int }

func (o *once) MarshalJSON() ([]byte, error) {
	if o.n++; o.n == 1 {
		return []byte(`"` + bad + `"`), nil
	}

	return []byte(`"a"`), nil
}

type order struct {
	embedded

	Ref     string            `json:"ref"`
	Code    *string           `json:"code,omitempty"`
	Lines   []line            `json:"lines,omitempty"`
	Pair    [2]string         `json:"pair"`
	Meta    map[string]string `json:"meta,omitempty"`
	ByKey   map[textKey]line  `json:"byKey,omitempty"`
	Coded   map[codedKey]int  `json:"coded,omitempty"`
	Digits  []digit           `json:"digits,omitempty"`
	Any     any               `json:"any,omitempty"`
	Raw     json.RawMessage   `json:"raw,omitempty"`
	Own     own               `json:"own,omitempty"`
	Pointer ownPointer        `json:"pointer"`
	Text    ownText           `json:"text"`
	Bytes   []byte            `json:"bytes,omitempty"`
	Quoted  string            `json:"quoted,string"`
	Local   string            `json:"-"`
	hidden  string
}

// The error names the field and never its value, whether the caller's error is
// given or not.
func TestMarshal_refuses(t *testing.T) {
	code := bad
	for field, change := range map[string]func(*order){
		"Note":          func(o *order) { o.Note = bad },
		"ref":           func(o *order) { o.Ref = bad },
		"code":          func(o *order) { o.Code = &code },
		"lines[1].name": func(o *order) { o.Lines = []line{{valid}, {bad}} },
		"pair[1]":       func(o *order) { o.Pair[1] = bad },
		"meta (a value)": func(o *order) {
			o.Meta = map[string]string{"a": valid, "b": bad}
		},
		"meta (a key)":         func(o *order) { o.Meta = map[string]string{bad: "a"} },
		"byKey (a key)":        func(o *order) { o.ByKey = map[textKey]line{bad: {}} },
		"byKey (a value).name": func(o *order) { o.ByKey = map[textKey]line{"a": {bad}} },
		"coded (a key)":        func(o *order) { o.Coded = map[codedKey]int{bad: 1} },
		"digits[1]":            func(o *order) { o.Digits = []digit{'a', 0xca} },
		"any":                  func(o *order) { o.Any = bad },
		"any[0]":               func(o *order) { o.Any = []any{bad} },
		"any.Name (a value)":   func(o *order) { o.Any = struct{ Name map[string]string }{map[string]string{"a": bad}} },
		"any.name":             func(o *order) { o.Any = &line{bad} },
		"raw":                  func(o *order) { o.Raw = json.RawMessage(`{"a":"` + bad + `"}`) },
		"own":                  func(o *order) { o.Own = own(`"` + bad + `"`) },
		"pointer":              func(o *order) { o.Pointer.raw = `"` + bad + `"` },
		"text":                 func(o *order) { o.Text.s = bad },
		"quoted":               func(o *order) { o.Quoted = bad },
	} {
		in := order{Ref: "a", Pointer: ownPointer{raw: "1"}} // no U+FFFD of its own
		change(&in)
		for _, is := range []error{errRefused, nil} {
			body, err := Marshal(&in, "shop", is)
			require.Error(t, err, field)
			assert.Nil(t, body, field)
			assert.Equal(t, "shop: "+field+" is not valid UTF-8", err.Error())
			assert.NotContains(t, err.Error(), mark)
			assert.Equal(t, is != nil, errors.Is(err, errRefused), field)
		}
	}
}

func TestMarshal_refusesTheWhole(t *testing.T) {
	for want, in := range map[string]any{
		"the request": bad, "the request (a value)": map[string]string{"a": bad}, "[0]": []string{bad},
	} {
		_, err := Marshal(in, "shop", nil)
		assert.EqualError(t, err, "shop: "+want+" is not valid UTF-8")
	}
	// The bytes that would be sent decide, not what a second look finds.
	_, err := Marshal(new(once), "shop", nil)
	assert.EqualError(t, err, "shop: the request is not valid UTF-8")
}

// Text that is valid is sent as encoding/json writes it, a U+FFFD in it too.
// What does not reach the body is not checked, and bytes are sent as base64.
func TestMarshal_sameBytes(t *testing.T) {
	code := valid
	in := order{
		embedded: embedded{valid}, Ref: valid, Code: &code, Lines: []line{{valid}}, Meta: map[string]string{valid: valid}, Any: valid,
		Raw: json.RawMessage(`{ "a" : "` + "\ufffd" + `\ufffd" }`), Own: own(`"\ufffd"`), Pointer: ownPointer{raw: `"\ufffd"`},
		Text: ownText{valid}, Bytes: []byte(bad), Quoted: valid, Local: bad, hidden: bad,
	}
	for _, v := range []any{&in, []line{{"a"}}, map[string]int{"a": 1}, nil, (*order)(nil), line{"\ufffd"}} {
		want, err := json.Marshal(v)
		require.NoError(t, err)
		got, err := Marshal(v, "shop", errRefused)
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got))
	}
	_, err := Marshal(func() {}, "shop", errRefused)
	require.Error(t, err)
	assert.NotErrorIs(t, err, errRefused)
}

func TestString(t *testing.T) {
	require.NoError(t, String(valid, "ref", "shop", nil))
	err := String(bad, "ref", "shop", errRefused)
	require.ErrorIs(t, err, errRefused)
	assert.EqualError(t, err, "shop: ref is not valid UTF-8")
}

func TestURL(t *testing.T) {
	for _, tc := range []struct{ path, query, want string }{
		{"/a/" + url.PathEscape("Київ \ufffd%"), url.Values{"ref": {valid}}.Encode(), ""},
		{"/a", "", ""},
		{"/a/" + url.PathEscape(bad), "", "an identifier in the path"},
		{"/a", url.Values{"a": {valid}, "ref": {valid, bad}}.Encode(), "ref"},
		{"/a", url.Values{bad: {"a"}}.Encode(), "a name in the query"},
	} {
		u, err := url.Parse(tc.path + "?" + tc.query)
		require.NoError(t, err)
		err = URL(u, "shop", errRefused)
		if tc.want == "" {
			assert.NoError(t, err)

			continue
		}
		require.ErrorIs(t, err, errRefused)
		assert.Equal(t, "shop: "+tc.want+" is not valid UTF-8", err.Error())
	}
}

func BenchmarkMarshal(b *testing.B) {
	in := order{Ref: "ref", Lines: []line{{"Кава"}, {"Чай"}}, Meta: map[string]string{"a": "b"}, Pointer: ownPointer{raw: "1"}}
	for name, encode := range map[string]func() ([]byte, error){
		"json":    func() ([]byte, error) { return json.Marshal(&in) },
		"reqtext": func() ([]byte, error) { return Marshal(&in, "shop", errRefused) },
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := encode(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
