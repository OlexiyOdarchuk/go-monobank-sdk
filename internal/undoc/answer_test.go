package undoc_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// caught is an answer whose warns and reports a test reads.
type caught struct {
	undoc.Answer
	log *records
	at  undoc.Process
}

func answerOf(r *undoc.Registry, status int, model any, body string) caught {
	h := &records{}
	return caught{log: h, at: undoc.Process{Now: sendDay, Timeout: time.Minute}, Answer: undoc.Answer{
		Logger: slog.New(h), Where: whereClientInfo, Action: undoc.DecodedAsUnknown, Models: r,
		Seen: func() undoc.SeenParts {
			return undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: status,
				BodyType: reflect.TypeOf(model), Body: []byte(body)}
		},
	}}
}

// look decodes body into model and looks at its values. It returns what the
// warns of this call name.
func (c caught) look(t *testing.T, model any, body string) []string {
	t.Helper()
	require.NoError(t, json.Unmarshal([]byte(body), model))
	before := c.log.len()
	c.at.Values(c.Answer, model)

	return c.named(before)
}

func (c caught) named(from int) []string {
	out := []string{}
	for i := from; i < c.log.len(); i++ {
		_, after, _ := strings.Cut(c.log.attr(i, "text"), "answered 200, and ")
		text, _, _ := strings.Cut(after, ", which")
		out = append(out, text)
	}

	return out
}

func accounts(types ...string) string {
	rows := make([]string, len(types))
	for i, v := range types {
		rows[i] = fmt.Sprintf(`{"type":%q}`, v)
	}

	return `{"accounts":[` + strings.Join(rows, ",") + `]}`
}

func TestAnswerValues(t *testing.T) {
	for name, tt := range map[string]struct {
		body string
		want []string
	}{
		"known":            {accounts("black", "white"), nil},
		"no list":          {`{}`, nil},
		"null":             {`null`, nil},
		"absent and empty": {`{"accounts":[{},{"type":null},{"type":""}]}`, nil},
		"spaces":           {accounts("  ", "\u00a0"), nil},
		"spaces around":    {accounts(" black "), []string{`accounts[].type was a value`}},
		"unknown":          {accounts("black", "newCard"), []string{`accounts[].type was "newCard"`}},
		"the same twice":   {accounts("newCard", "black", "newCard"), []string{`accounts[].type was "newCard"`}},
		"two":              {accounts("a", "b"), []string{`accounts[].type was "a"`, `accounts[].type was "b"`}},
		"many and one":     {accounts("x", "x", "x", "x", "y"), []string{`accounts[].type was "x"`, `accounts[].type was "y"`}},
		"another case":     {accounts("BLACK"), []string{`accounts[].type was "BLACK"`}},
	} {
		t.Run(name, func(t *testing.T) {
			fresh(t)
			c := answerOf(registry(), 200, clientInfo{}, tt.body)
			assert.ElementsMatch(t, tt.want, c.look(t, new(clientInfo), tt.body))
			assert.Empty(t, c.look(t, new(clientInfo), tt.body), "once per process")
		})
	}
}

// The limit counts only what this process has not finished with, so a fifth
// value behind the same four is seen the next time.
func TestAnswerValues_FourAtOnce(t *testing.T) {
	fresh(t)
	body := accounts("a", "bb", "ccc", "dddd", "eeeee")
	c := answerOf(registry(), 200, clientInfo{}, body)
	assert.Len(t, c.look(t, new(clientInfo), body), 4)
	assert.Equal(t, []string{`accounts[].type was "eeeee"`}, c.look(t, new(clientInfo), body))
	built := undoc.Built()
	assert.Empty(t, c.look(t, new(clientInfo), body))
	assert.Equal(t, built, undoc.Built(), "nothing is built for a repeat")
}

type (
	inner struct {
		Kind accountType `json:"kind"`
	}
	walked struct {
		inner
		*Outer
		Ptr      *accountType           `json:"ptr"`
		List     []*accountType         `json:"list"`
		Deep     [][]inner              `json:"deep"`
		Self     *walked                `json:"self"`
		Map      map[string]accountType `json:"map"`
		Untagged accountType
		Hidden   accountType `json:"-"`
		Plain    string      `json:"plain"`
		Any      any         `json:"any"`
	}
	// Outer is exported, so encoding/json can fill the pointer.
	Outer struct {
		Out accountType `json:"out"`
	}
)

func TestAnswerValues_EveryPlace(t *testing.T) {
	for body, want := range map[string]string{
		`{"kind":"x"}`:                               "kind",
		`{"out":"x"}`:                                "out",
		`{"ptr":"x"}`:                                "ptr",
		`{"list":[null,"black","x"]}`:                "list[]",
		`{"deep":[[],[{"kind":"x"}]]}`:               "deep[][].kind",
		`{"self":{"self":{"kind":"x"}}}`:             "self.self.kind",
		`{"map":{"k":"x"}}`:                          "",
		`{"Untagged":"x","-":"x"}`:                   "",
		`{"plain":"x","any":{"kind":"x"}}`:           "",
		`{"KIND":"x"}`:                               "kind",
		`{"kind":"black","self":null,"out":"white"}`: "",
	} {
		t.Run(body, func(t *testing.T) {
			fresh(t)
			var item walked
			c := answerOf(registry(), 200, item, body)
			want := want
			got := c.look(t, &item, body)
			if want == "" {
				assert.Empty(t, got)
				return
			}
			assert.Equal(t, []string{want + ` was "x"`}, got)

			fresh(t)
			var list []walked
			c = answerOf(registry(), 200, list, "["+body+"]")
			assert.Equal(t, []string{"[]." + want + ` was "x"`}, c.look(t, &list, "["+body+"]"))
		})
	}
	fresh(t)
	c := answerOf(registry(), 200, nil, `{}`)
	for _, v := range []any{nil, (*clientInfo)(nil), 5, "x", struct{}{}} {
		assert.NotPanics(t, func() { c.at.Values(c.Answer, v) })
	}
	assert.Zero(t, c.log.len())
}

// A path is part of what is unknown.
func TestAnswerValues_SameValueAtTwoPaths(t *testing.T) {
	fresh(t)
	const body = `{"kind":"x","ptr":"x"}`
	c := answerOf(registry(), 200, walked{}, body)
	assert.ElementsMatch(t, []string{`kind was "x"`, `ptr was "x"`}, c.look(t, new(walked), body))
}

// readsNumbers takes a type sent as a number, as the lenient decoders do.
type readsNumbers struct {
	Type accountType `json:"type"`
}

func (r *readsNumbers) UnmarshalJSON(data []byte) error {
	var w struct {
		Type json.RawMessage `json:"type"`
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	r.Type = accountType(strings.Trim(string(w.Type), `"`))

	return nil
}

func TestAnswerValues_TheTypeItCameAs(t *testing.T) {
	type list struct {
		Rows []readsNumbers `json:"rows"`
	}
	long := `{"pad":"` + strings.Repeat("a", undoc.MaxScan) + `","rows":[{"type":7}]}`
	for _, tt := range []struct{ name, body, raw, want string }{
		{"a string", `{"rows":[{"type":"7"}]}`, "", "string"},
		{"a number", `{"rows":[{"type":7}]}`, "", "integer"},
		{"a fraction", `{"rows":[{"type":7.5}]}`, "", "number"},
		{"a bool", `{"rows":[{"type":true}]}`, "", "boolean"},
		// The rows in v may be fewer than in the body.
		{"a later row", `{"rows":[{"type":7}]}`, `{"rows":[5,{},{"type":"black"},{"type":7}]}`, "integer"},
		{"the last of repeated keys", `{"rows":[{"type":7}]}`, `{"rows":[{"type":"7","type":7}]}`, "integer"},
		{"not in the body", `{"rows":[{"type":7}]}`, `{"rows":{"a":{"type":7}}}`, "string"},
		{"not an object", `{"rows":[{"type":7}]}`, `[7]`, "string"},
		{"not JSON", `{"rows":[{"type":7}]}`, `{"rows":[{"type":7}`, "string"},
		{"no body", `{"rows":[{"type":7}]}`, " ", "string"},
		{"a long body", long, "", "string"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fresh(t)
			raw := tt.raw
			if raw == "" {
				raw = tt.body
			}
			var got []*undoc.Report
			undoc.Configure(&undoc.Settings{OnReport: func(r *undoc.Report) { got = append(got, r) }})
			c := answerOf(registry(), 200, list{}, raw)
			c.look(t, new(list), tt.body)
			undoc.WaitIdle()
			require.Len(t, got, 1)
			assert.Contains(t, string(got[0].JSON()), `"type":"`+tt.want+`"},"action"`)
		})
	}
}

// The same value in the answer of another endpoint is another report.
func TestAnswerValues_AnotherWhere(t *testing.T) {
	fresh(t)
	body := accounts("newCard")
	c := answerOf(registry(), 200, clientInfo{}, body)
	assert.Len(t, c.look(t, new(clientInfo), body), 1)
	c.Where = whereStatement
	assert.Len(t, c.look(t, new(clientInfo), body), 1)
	c.Action = undoc.Answered200ToOnUnknownType
	assert.Len(t, c.look(t, new(clientInfo), body), 1)
}

// What the process remembers is bounded; past that one report a minute is
// built for all the behaviours it does not remember.
func TestAnswerValues_BoundedMemory(t *testing.T) {
	fresh(t)
	body := accounts("newCard")
	var v clientInfo
	require.NoError(t, json.Unmarshal([]byte(body), &v))
	c := answerOf(registry(), 200, clientInfo{}, body)
	seen := c.Seen()
	all := func() int {
		before := undoc.Built()
		for n := range 1024 + 5 {
			c.Answer.Seen = func() undoc.SeenParts {
				s := seen
				s.Options = undoc.Options(n)

				return s
			}
			c.at.Values(c.Answer, &v)
		}

		return undoc.Built() - before
	}
	own := errors.New("x")
	_, n := unparsedAt(t, `{"clientId":[]}`, 0, own)
	assert.Equal(t, 1, n)
	assert.Equal(t, 1023+1, all())
	assert.Zero(t, all())
	c.at.Now = c.at.Now.Add(time.Minute - 1)
	assert.Zero(t, all())
	other := errors.New("without a place, where nothing was seen yet")
	unparsed := func(after time.Duration) int {
		u := answerOf(registry(), 200, clientInfo{}, `{"clientId":[]}`)
		u.Where, u.Action = whereStatement, undoc.ReturnedDecodeError
		u.at.Now = u.at.Now.Add(after)
		before := undoc.Built()
		u.at.Unparsed(u.Answer, other)

		return undoc.Built() - before
	}
	assert.Zero(t, unparsed(time.Minute-1))
	c.at.Now = c.at.Now.Add(1)
	assert.Equal(t, 1, all())
	assert.Zero(t, unparsed(time.Minute+time.Second), "one for all of them")
	assert.Equal(t, 1, unparsed(2*time.Minute))
	c.at.Now = c.at.Now.Add(time.Minute)
	assert.Zero(t, all())
	c.at.Now = c.at.Now.Add(-time.Hour)
	assert.Equal(t, 1, all(), "the clock went back")
	assert.Equal(t, 1024, undoc.StateForTests()[4], "remembered")

	// What is in it is still kept up to date.
	_, n = unparsedAt(t, `{"clientId":[]}`, time.Minute, own)
	assert.Equal(t, 1, n)
	_, n = unparsedAt(t, `{"clientId":[]}`, time.Minute+time.Second, own)
	assert.Zero(t, n)
}

func TestAnswerValues_EnumRegisteredLater(t *testing.T) {
	fresh(t)
	r := registry()
	const body = `{"gender":"x"}`
	c := answerOf(r, 200, person{}, body)
	assert.Empty(t, c.look(t, new(person), body))
	undoc.Enum[gender](r, "man")
	assert.Len(t, c.look(t, new(person), body), 1)
}

// All unknown values of a sensitive enum are one behaviour.
func TestAnswerValues_Sensitive(t *testing.T) {
	fresh(t)
	r := sensitiveRegistry()
	undoc.Enum[gender](r, "man")
	const body = `{"list":[{"documentType":"newCard","gender":"a"},{"documentType":"IvanPetrenko","gender":"b"}]}`
	c := answerOf(r, 200, contacts{}, body)
	assert.ElementsMatch(t, []string{"list[].documentType was a value", "list[].gender was a value"}, c.look(t, new(contacts), body))
	built := undoc.Built()
	assert.Empty(t, c.look(t, new(contacts), strings.ReplaceAll(body, "newCard", "other")))
	assert.Equal(t, built, undoc.Built())
	assertNoMarker(t, "log", logText(c.log))
}

// What a limit dropped is built again and goes later.
func TestAnswerValues_DroppedByALimit(t *testing.T) {
	fresh(t)
	entered, release := make(chan string, 8), make(chan struct{})
	undoc.Configure(&undoc.Settings{OnReport: func(r *undoc.Report) {
		entered <- r.Signature()
		<-release
	}})
	body := accounts("a", "bb", "ccc")
	c := answerOf(registry(), 200, clientInfo{}, body)
	assert.Len(t, c.look(t, new(clientInfo), body), 3)
	first, second := <-entered, <-entered
	built := undoc.Built()
	assert.Empty(t, c.look(t, new(clientInfo), body))
	assert.Equal(t, built, undoc.Built(), "no slot is free, so nothing is built")
	assert.Equal(t, []string{`accounts[].type was "white_2"`}, c.look(t, new(clientInfo), accounts("a", "white_2")),
		"a warn needs no slot")
	close(release)
	undoc.WaitIdle()
	assert.Empty(t, entered, "two at a time")

	assert.Empty(t, c.look(t, new(clientInfo), body), "all were warned about")
	undoc.WaitIdle()
	require.Len(t, entered, 1)
	assert.NotContains(t, []string{first, second}, <-entered)
	c.look(t, new(clientInfo), accounts("white_2"))
	undoc.WaitIdle()
	require.Len(t, entered, 1)

	built = undoc.Built()
	c.look(t, new(clientInfo), body)
	assert.Equal(t, built, undoc.Built())
}

// An hour that is full is not the end either.
func TestAnswerValues_FullHour(t *testing.T) {
	fresh(t)
	var got int
	undoc.Configure(&undoc.Settings{OnReport: func(*undoc.Report) { got++ }})
	c := answerOf(registry(), 200, clientInfo{}, "")
	one := func(n int) {
		body := accounts(strings.Repeat("a", n))
		c.look(t, new(clientInfo), body)
		undoc.WaitIdle()
	}
	for n := range 21 {
		one(n + 1)
	}
	require.Equal(t, 20, got)
	built := undoc.Built()
	one(21)
	require.Equal(t, 20, got)
	assert.Equal(t, built, undoc.Built(), "nothing is built for a full hour")
	c.at.Now = c.at.Now.Add(time.Hour)
	one(21)
	assert.Equal(t, 21, got)
}

// A report that may never be sent is not built again and again.
func TestAnswerValues_Held(t *testing.T) {
	fresh(t)
	autoreport(nil)
	body := accounts("newCard")
	c := answerOf(registry(), 200, clientInfo{}, body)
	c.at.Program.Test = true
	assert.Len(t, c.look(t, new(clientInfo), body), 1)
	built := undoc.Built()
	c.look(t, new(clientInfo), body)
	assert.Equal(t, built, undoc.Built())

	// Another client may not be held for the same reason.
	seen := c.Seen
	c.Answer.Seen = func() undoc.SeenParts {
		s := seen()
		s.Options = undoc.OptBaseURL

		return s
	}
	c.look(t, new(clientInfo), body)
	assert.Equal(t, built+1, undoc.Built())
	c.Via.KeysFromBank = true
	c.look(t, new(clientInfo), body)
	assert.Equal(t, built+2, undoc.Built())
	c.Via.Options = undoc.OptBaseURL
	c.look(t, new(clientInfo), body)
	assert.Equal(t, built+3, undoc.Built())
}

// The version of a test binary is never sent, so this looks at the last step
// alone.
func TestPassedOver(t *testing.T) {
	fresh(t)
	rep := snapshotReports()["unknown-value"]
	p := undoc.Process{Now: sendDay}
	assert.False(t, p.PassedOver(rep, false), "no warn yet")
	undoc.Notice(silent, rep)
	assert.True(t, p.PassedOver(rep, false), "nothing is to be sent")
	autoreport(nil)
	assert.False(t, p.PassedOver(rep, false), "still to be sent")
	assert.True(t, p.PassedOver(rep, true), "held")
	require.True(t, p.Begin(rep))
	assert.True(t, p.PassedOver(rep, false))
}

func TestAnswerValues_NewSettings(t *testing.T) {
	fresh(t)
	body := accounts("newCard")
	c := answerOf(registry(), 200, clientInfo{}, body)
	assert.Len(t, c.look(t, new(clientInfo), body), 1)
	got := make(chan *undoc.Report, 1)
	undoc.Configure(&undoc.Settings{OnReport: func(r *undoc.Report) { got <- r }})
	assert.Empty(t, c.look(t, new(clientInfo), body))
	undoc.WaitIdle()
	assert.Len(t, got, 1, "the first report since OnReport was set")
}

func TestAnswerValues_Capture(t *testing.T) {
	fresh(t)
	body := accounts("newCard")
	c := answerOf(registry(), 200, clientInfo{}, body)
	c.look(t, new(clientInfo), body)
	n := 0
	stop, ok := undoc.Capture(func(*undoc.Report) { n++ })
	require.True(t, ok)
	c.look(t, new(clientInfo), body)
	c.look(t, new(clientInfo), body)
	stop()
	assert.Equal(t, 1, n)
}

func TestAnswerValues_Concurrent(t *testing.T) {
	fresh(t)
	body := accounts("a", "bb", "ccc")
	c := answerOf(registry(), 200, clientInfo{}, body)
	var v clientInfo
	require.NoError(t, json.Unmarshal([]byte(body), &v))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { c.Values(&v) })
	}
	wg.Wait()
	assert.Equal(t, 3, c.log.len())
}

func TestAnswer_PanicStaysInside(t *testing.T) {
	fresh(t)
	c := answerOf(registry(), 200, clientInfo{}, "")
	c.Answer.Seen = func() undoc.SeenParts { panic("IvanPetrenko") }
	assert.NotPanics(t, func() { c.Values(&clientInfo{Accounts: []account{{Type: "x"}}}) })
	assert.True(t, undoc.Stopped())
	assertNoMarker(t, "log", logText(c.log))
}

func TestAnswerUnparsed(t *testing.T) {
	fresh(t)
	try := func(body string) (reasons []string, built int) {
		c := answerOf(registry(), 200, clientInfo{}, body)
		c.Action = undoc.ReturnedDecodeError
		before := undoc.Built()
		err := json.Unmarshal([]byte(body), new(clientInfo))
		require.Error(t, err)
		c.at.Unparsed(c.Answer, err)

		return c.named(0), undoc.Built() - before
	}
	const text = `{"accounts":[{"balance":"IvanPetrenko"}]}`
	got, _ := try(text)
	require.Len(t, got, 1)
	got, built := try(strings.Replace(text, "IvanPetrenko", "other", 1))
	assert.Empty(t, got)
	assert.Zero(t, built, "the same field and types")
	for _, body := range []string{
		`{"accounts":[{"id":5}]}`,
		`{"accounts":[{"iban":5}]}`,           // another field of the same type
		`{"accounts":[{"balance":[]}]}`,       // another type
		`{"accounts":[{"currencyCode":"x"}]}`, // another field
		`{"accounts":{}}`,
		`{"clientId":5}`,
		`[]`,
	} {
		got, _ = try(body)
		assert.Len(t, got, 1, body)
	}
	_, built = try(`{"accounts":[{"iban":67}]}`)
	assert.Zero(t, built, "another number")
	got, _ = try(`{"accounts":[{"currencyCode":1.5}]}`)
	assert.Len(t, got, 1)
	_, built = try(`{"accounts":[{"currencyCode":2.5}]}`)
	assert.Zero(t, built, "the error quotes the number")
}

// unparsedAt looks at body, which does not decode, after a time since the
// start of the test.
func unparsedAt(t *testing.T, body string, after time.Duration, err error) (reasons []string, built int) {
	t.Helper()
	c := answerOf(registry(), 200, clientInfo{}, body)
	c.Action = undoc.ReturnedDecodeError
	c.at.Now = c.at.Now.Add(after)
	if err == nil {
		err = json.Unmarshal([]byte(body), new(clientInfo))
		require.Error(t, err)
	}
	before := undoc.Built()
	c.at.Unparsed(c.Answer, err)

	return c.named(0), undoc.Built() - before
}

// An error that does not say where it is may hide another behaviour each
// time, so its reports are built again, once a minute.
func TestAnswerUnparsed_WithoutAPlace(t *testing.T) {
	for name, err := range map[string]error{
		"own error":   errors.New("x"),
		"syntax":      &json.SyntaxError{},
		"cut":         fmt.Errorf("x: %w", io.ErrUnexpectedEOF),
		"no field":    &json.UnmarshalTypeError{Value: "string", Type: reflect.TypeFor[int]()},
		"no type":     &json.UnmarshalTypeError{Value: "string", Field: "clientId"},
		"other field": &json.UnmarshalTypeError{Value: "string", Field: "balance", Type: reflect.TypeFor[int]()},
	} {
		t.Run(name, func(t *testing.T) {
			fresh(t)
			got, built := unparsedAt(t, `{"clientId":[]}`, 0, err)
			assert.Len(t, got, 1)
			assert.Equal(t, 1, built)
			_, built = unparsedAt(t, `{"name":[]}`, time.Minute-1, err)
			assert.Zero(t, built)
			got, built = unparsedAt(t, `{"name":[]}`, time.Minute, err)
			assert.Len(t, got, 1)
			assert.Equal(t, 1, built)
			_, built = unparsedAt(t, `{"name":[]}`, 2*time.Minute-1, err)
			assert.Zero(t, built)
			_, built = unparsedAt(t, `{"name":[]}`, 0, err)
			assert.Equal(t, 1, built, "the clock went back")

			got, _ = unparsedAt(t, `{"accounts":[{"id":5}]}`, 0, nil)
			assert.Len(t, got, 1, "an error with a place does not wait")
		})
	}
}

// Go 1.27 has the position in a list and the key of a map in the error's
// Field, and Go 1.26 has not. The first are data and make no key of their own.
func TestAnswerUnparsed_FieldOfTheError(t *testing.T) {
	const body = `{"accounts":[{"id":5}]}`
	at := func(field string) error {
		return &json.UnmarshalTypeError{Value: "number", Field: field, Type: reflect.TypeFor[string]()}
	}
	fresh(t)
	for i, field := range []string{"accounts.id", "accounts.0.id", "accounts.17.id", "ACCOUNTS.1.Id"} {
		_, built := unparsedAt(t, body, time.Duration(i)*time.Hour, at(field))
		assert.Equal(t, i == 0, built == 1, field)
	}
	for _, field := range []string{"", "0", "accounts", "accounts.id.x", "accounts.x.id", "accounts.0.", "0.accounts.id", "metadata.IvanPetrenko"} {
		fresh(t)
		_, built := unparsedAt(t, body, 0, at(field))
		assert.Equal(t, 1, built, field)
		_, built = unparsedAt(t, body, time.Second, at(field))
		assert.Zero(t, built, field)
		_, built = unparsedAt(t, body, time.Minute, at(field))
		assert.Equal(t, 1, built, field)
	}
	fresh(t)
	for n := range 5 { // another key each time
		_, built := unparsedAt(t, body, time.Second, at(fmt.Sprintf("metadata.%d.x", n)))
		assert.Equal(t, n == 0, built == 1)
	}
}

// The key is that of the error, and the report may be about something else.
func TestAnswerUnparsed_ReportOfAnotherPlace(t *testing.T) {
	const both, one = `{"accounts":[{"iban":5,"id":5}]}`, `{"accounts":[{"iban":5}]}`
	fresh(t)
	got, _ := unparsedAt(t, both, 0, nil)
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "accounts[].id was")
	_, built := unparsedAt(t, both, time.Second, nil)
	assert.Zero(t, built, "once a minute")
	got, _ = unparsedAt(t, one, time.Minute, nil)
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "accounts[].iban was")
	_, built = unparsedAt(t, one, time.Hour, nil)
	assert.Zero(t, built, "now the place is known")

	fresh(t)
	const small = `{"accounts":[{"balance":"x"}]}`
	long := `{"accounts":[{"balance":"x"}],"pad":"` + strings.Repeat("a", undoc.MaxScan) + `"}`
	got, _ = unparsedAt(t, long, 0, nil)
	assert.Len(t, got, 1)
	got, _ = unparsedAt(t, small, time.Minute, nil)
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "accounts[].balance was")
}

func TestAnswerStatus(t *testing.T) {
	fresh(t)
	listed := undoc.EndpointWith(200, 400)
	try := func(status int, known bool, body string) (warns, built int) {
		c := answerOf(registry(), status, nil, body)
		c.Action = undoc.ReturnedAPIError
		before := undoc.Built()
		c.at.Status(c.Answer, listed, known)

		return c.log.len(), undoc.Built() - before
	}
	for _, tt := range []struct {
		status       int
		known        bool
		body         string
		warns, built int
	}{
		{400, true, `{"errCode":"x"}`, 0, 0},
		{500, false, `{}`, 0, 0},
		{409, true, ``, 0, 0},
		{409, true, `<html>`, 0, 0},
		{409, true, `{"errCode":"x"}`, 1, 1},
		{409, true, `{"errCode":"y"}`, 0, 0},
		{409, true, `["x"]`, 1, 1},  // another type of body
		{400, false, `["x"]`, 0, 1}, // the signature has no status
		{400, false, `["y"]`, 0, 0},
	} {
		warns, built := try(tt.status, tt.known, tt.body)
		assert.Equal(t, tt.warns, warns, "%d %s", tt.status, tt.body)
		assert.Equal(t, tt.built, built, "%d %s", tt.status, tt.body)
	}
}

func TestUndescribed(t *testing.T) {
	type model struct {
		walked
		Own readsNumbers `json:"own"`
		G   gender       `json:"g"`
	}
	r := registry()
	inMaps := []string{
		"undoc_test.model.map{}: an enum the walk does not reach",
		"undoc_test.model.self.map{}: an enum the walk does not reach",
	}
	assert.Equal(t, []string{
		"undoc_test.model.g: the enum undoc_test.gender",
		inMaps[0],
		"undoc_test.model.own.type: an enum the schema does not have",
		"undoc_test.model.own: the decoder of undoc_test.readsNumbers",
		inMaps[1],
	}, r.Undescribed(reflect.TypeFor[model]()))
	r.Keys(reflect.TypeFor[readsNumbers](), reflect.TypeFor[readsNumbers]())
	undoc.Enum[gender](r, "man")
	assert.Equal(t, inMaps, r.Undescribed(reflect.TypeFor[model]()))

	// The schema of a type may be that of another, which the walk never sees.
	type wire struct {
		Type  accountType `json:"type"`
		State accountType `json:"state"`
	}
	r = registry()
	r.Keys(reflect.TypeFor[readsNumbers](), reflect.TypeFor[wire]())
	assert.Equal(t, []string{"undoc_test.readsNumbers.state: an enum the walk does not reach"},
		r.Undescribed(reflect.TypeFor[readsNumbers]()))
}

func statement(n int, last string) (v clientInfo, body []byte) {
	for i := range n {
		v.Accounts = append(v.Accounts, account{ID: "kKGVoZuHWzqVoZuH", Type: accountBlack, Balance: int64(i), IBAN: "UA213223130000026007233566001"})
	}
	v.Accounts[n-1].Type = accountType(last)
	body, _ = json.Marshal(v)

	return v, body
}

// BenchmarkAnswerValues is the walk over 500 rows with an enum each, beside
// decoding them.
func BenchmarkAnswerValues(b *testing.B) {
	v, body := statement(500, "black")
	b.Run("decode", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = json.Unmarshal(body, new(clientInfo))
		}
	})
	for _, last := range []string{"black", "newCard"} {
		b.Run("values/"+last, func(b *testing.B) {
			undoc.ResetForTests()
			b.Cleanup(undoc.ResetForTests)
			v.Accounts[499].Type = accountType(last)
			c := answerOf(registry(), 200, clientInfo{}, string(body))
			b.ReportAllocs()
			for b.Loop() {
				c.Values(&v)
			}
		})
	}
}
