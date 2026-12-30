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
		"spaces":           {accounts("  "), []string{`accounts[].type was a value`}},
		"unknown":          {accounts("black", "newCard"), []string{`accounts[].type was "newCard"`}},
		"the same twice":   {accounts("newCard", "black", "newCard"), []string{`accounts[].type was "newCard"`}},
		"two":              {accounts("a", "b"), []string{`accounts[].type was "a"`, `accounts[].type was "b"`}},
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
	close(release)
	undoc.WaitIdle()
	assert.Empty(t, entered, "two at a time")

	assert.Empty(t, c.look(t, new(clientInfo), body), "all were warned about")
	undoc.WaitIdle()
	require.Len(t, entered, 1)
	assert.NotContains(t, []string{first, second}, <-entered)

	built := undoc.Built()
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
	one(21)
	require.Equal(t, 20, got)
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
}

// The version of a test binary is never sent, so this looks at the last step
// alone.
func TestFinish(t *testing.T) {
	fresh(t)
	rep := snapshotReports()["unknown-value"]
	assert.False(t, undoc.Finish(rep, ""), "no warn yet")
	autoreport(nil)
	undoc.Notice(silent, rep)
	assert.False(t, undoc.Finish(rep, ""), "still to be sent")
	assert.True(t, undoc.Finish(rep, "a reason"))
	autoreport(nil)
	require.True(t, undoc.Process{Now: sendDay}.Begin(rep))
	assert.True(t, undoc.Finish(rep, ""))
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
		`{"accounts":`, // not JSON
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
	_, built = try(`{"accoun`)
	assert.Zero(t, built)

	// An error that tells nothing of the place has no shortcut, so another
	// field is not lost behind the first.
	c := answerOf(registry(), 200, clientInfo{}, `{"clientId":[]}`)
	before := undoc.Built()
	for range 2 {
		c.at.Unparsed(c.Answer, errors.New("x"))
	}
	assert.Equal(t, before+2, undoc.Built())
	assert.Equal(t, 1, c.log.len())
	assert.NotPanics(t, func() { c.at.Unparsed(c.Answer, &json.UnmarshalTypeError{Field: "x"}) })
	assert.NotPanics(t, func() { c.at.Unparsed(c.Answer, fmt.Errorf("x: %w", io.ErrUnexpectedEOF)) })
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
	assert.Equal(t, []string{
		"undoc_test.model.g: the enum undoc_test.gender",
		"undoc_test.model.own: the decoder of undoc_test.readsNumbers",
	}, r.Undescribed(reflect.TypeFor[model]()))
	r.Keys(reflect.TypeFor[readsNumbers](), reflect.TypeFor[readsNumbers]())
	undoc.Enum[gender](r, "man")
	assert.Empty(t, r.Undescribed(reflect.TypeFor[model]()))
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
