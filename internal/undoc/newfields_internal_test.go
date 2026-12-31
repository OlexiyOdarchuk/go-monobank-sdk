package undoc

import (
	"encoding/json"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type (
	fieldsRow struct {
		ID     string `json:"id"`
		Person struct {
			Kind string `json:"kind"`
		} `json:"gender"`
		Next *fieldsRow `json:"next"`
	}
	fieldsBody struct {
		Name     string                      `json:"name"`
		Untagged int                         //nolint:tagliatelle // what is tested
		Rows     []fieldsRow                 `json:"rows"`
		ByID     map[string]fieldsRow        `json:"byId"`
		Raw      json.RawMessage             `json:"raw"`
		Any      any                         `json:"any"`
		Own      ownDecoder                  `json:"own"`
		Soft     softRow                     `json:"soft"`
		Deep     map[string]map[string]int64 `json:"deep"`
		Keyed    keyedRow                    `json:"keyed"`
	}
	keyedRow   struct{ A int }
	ownDecoder struct{ A int }
	softRow    struct{ fieldsRow }
)

func (*ownDecoder) UnmarshalJSON([]byte) error { return nil }
func (*keyedRow) UnmarshalJSON([]byte) error   { return nil }
func (*softRow) UnmarshalJSON([]byte) error    { return nil }
func (*softRow) ReadsAs() reflect.Type         { return reflect.TypeFor[fieldsRow]() }

func fieldsRegistry() *Registry {
	r := NewRegistry()
	r.Unread(reflect.TypeFor[fieldsRow](), "leftOut", "kept")
	r.Keys(reflect.TypeFor[keyedRow](), reflect.TypeFor[struct {
		A int `json:"a"`
	}]())
	r.Unread(reflect.TypeFor[keyedRow](), "leftOut")

	return r
}

// fieldsAnswer is an answer of an endpoint, whose warns go nowhere.
func fieldsAnswer(r *Registry, model reflect.Type, body string) Answer {
	return Answer{
		Logger: slog.New(slog.DiscardHandler), Where: EndpointOf(ClientPersonal, "GET", "/personal/client-info").Where(),
		Action: DecodedAsUnknown, Models: r,
		Seen: func() SeenParts {
			return SeenParts{Client: ClientPersonal, Attempt: 1, Status: 200, BodyType: model, Body: []byte(body)}
		},
	}
}

// asked makes the process one whose application asked for the reports, which
// it gets in the slice.
func asked(t *testing.T) *[]string {
	t.Helper()
	ResetForTests()
	t.Cleanup(ResetForTests)
	var got []string
	stop, ok := Capture(func(r *Report) { got = append(got, r.path.String()+" "+r.got.String()) })
	require.True(t, ok)
	t.Cleanup(stop)

	return &got
}

func TestNewFields_What(t *testing.T) {
	for name, tt := range map[string]struct {
		body string
		want []string
	}{
		"none":                          {`{"name":"a","rows":[{"id":"b"}]}`, nil},
		"at the top":                    {`{"name":"a","SECRET":"b"}`, []string{"? string"}},
		"of each type":                  {`{"a":1,"b":1.5,"c":true,"d":{"id":1}}`, []string{"? integer", "? number", "? boolean", "? object"}},
		"two of one type":               {`{"a":1,"b":2}`, []string{"? integer"}},
		"in a row":                      {`{"rows":[{"id":"a"},{"id":"b","x":[1]}]}`, []string{"rows[].? array"}},
		"inside another":                {`{"rows":[{"next":{"x":1}}]}`, []string{"rows[].next.? integer"}},
		"nothing inside a new one":      {`{"x":{"y":[{"z":1}],"name":"a"},"rows":[{"y":1}]}`, []string{"? object", "rows[].? integer"}},
		"null":                          {`{"x":null}`, nil},
		"null in one row of two":        {`{"rows":[{"x":null},{"x":"a"},{"x":null}]}`, []string{"rows[].? string"}},
		"null in all rows":              {`{"rows":[{"x":null},{"x":null}]}`, nil},
		"letter case":                   {`{"NAME":"a","rows":[{"Id":"b"}],"ROWS":[]}`, nil},
		"a field without a tag":         {`{"Untagged":1,"untagged":2}`, nil},
		"left out on purpose":           {`{"rows":[{"leftOut":1,"LeftOut":1}]}`, nil},
		"left out, another letter":      {"{\"rows\":[{\"\u212Aept\":1}]}", []string{"rows[].? integer"}}, // a Kelvin sign
		"left out of keys":              {`{"keyed":{"a":1,"leftOut":1}}`, nil},
		"one type in two places":        {`{"x":1,"rows":[{"x":1}]}`, []string{"? integer", "rows[].? integer"}},
		"left out, but not here":        {`{"leftOut":1}`, []string{"? integer"}},
		"keys of a map":                 {`{"byId":{"SECRET":{"id":"a","x":1}},"deep":{"a":{"b":1}}}`, nil},
		"any form":                      {`{"raw":{"x":1},"any":{"x":[{"y":1}]}}`, nil},
		"a decoder of its own":          {`{"own":{"x":1}}`, nil},
		"a lenient field":               {`{"soft":{"id":"a","x":1}}`, []string{"soft.? integer"}},
		"a lenient field left empty":    {`{"soft":[{"x":1}]}`, nil},
		"an object for a list":          {`{"rows":{"x":1}}`, nil},
		"a hidden name":                 {`{"gender_":1,"documentType":17}`, []string{"? integer", "? string"}},
		"a hidden field in a row":       {`{"rows":[{"gender":{"kind":"a","x":1}}]}`, nil},
		"a new hidden field, an object": {`{"documentType":{"x":1}}`, []string{"? string"}},
		"a key that repeats":            {`{"x":1,"x":"a"}`, []string{"? integer", "? string"}},
		"a key with other letters":      {`{"nаme":1}`, []string{"? integer"}}, // a Cyrillic letter
		"more than are told of at once": {`{"a":1,"b":1.5,"c":true,"d":{},"e":[]}`, []string{"? integer", "? number", "? boolean", "? object"}},
		"an empty error":                {`{"errCode":"","errText":"","rows":[{"errCode":""}]}`, []string{"rows[].? string"}},
		"an error, letter case":         {`{"ERRCODE":"a","ErrTEXT":"a"}`, nil},
		"no object":                     {`[1]`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got := asked(t)
			model := reflect.TypeFor[*fieldsBody]()
			fieldsAnswer(fieldsRegistry(), model, tt.body).NewFields(model, []byte(tt.body))
			assert.Equal(t, tt.want, *got)
			assert.False(t, stopped.Load(), "a panic")
		})
	}
}

// The rest of the new fields is told of by the next answers that are looked at.
func TestNewFields_TheFifthComesNext(t *testing.T) {
	got := asked(t)
	model := reflect.TypeFor[fieldsBody]()
	const body = `{"a":1,"b":1.5,"c":true,"d":{},"e":[]}`
	for range 2 {
		fieldsAnswer(fieldsRegistry(), model, body).NewFields(model, []byte(body))
	}
	assert.Equal(t, "? array", (*got)[4])
	assert.Len(t, *got, 5)
}

// By default nothing is looked for: a new field breaks nothing.
func TestNewFields_OnlyWhenAskedFor(t *testing.T) {
	model := reflect.TypeFor[fieldsBody]()
	for name, tt := range map[string]struct {
		settings *Settings
		want     bool
	}{
		"default":    {nil, false},
		"a logger":   {&Settings{Logger: slog.New(slog.DiscardHandler)}, false},
		"OnReport":   {&Settings{OnReport: func(*Report) {}}, true},
		"Autoreport": {&Settings{Autoreport: true}, true},
	} {
		t.Run(name, func(t *testing.T) {
			ResetForTests()
			t.Cleanup(ResetForTests)
			Configure(tt.settings)
			var log strings.Builder
			a := fieldsAnswer(fieldsRegistry(), model, `{"SECRET":1}`)
			a.Logger = slog.New(slog.NewTextHandler(&log, nil))
			a.NewFields(model, []byte(`{"SECRET":1}`))
			waitIdle(t)
			assert.Equal(t, tt.want, strings.Contains(log.String(), "level=WARN"), log.String())
			assert.Equal(t, tt.want, strings.Contains(log.String(), "had a field the SDK does not know, holding an integer"))
			assert.NotContains(t, log.String(), "SECRET")
		})
	}
}

func waitIdle(t *testing.T) {
	t.Helper()
	assert.Eventually(t, func() bool { return len(slots) == 0 }, 5*time.Second, time.Millisecond)
}

// looker looks at answers at the times it is told and says whether each was
// looked at.
type looker struct{ r *Registry }

func (l *looker) at(now time.Time, method string, model reflect.Type, pad int) bool {
	body := `{"x":1}` + strings.Repeat(" ", pad)
	a := fieldsAnswer(l.r, model, body)
	a.Where = EndpointOf(ClientPersonal, method, "/personal/client-info").Where()
	p := thisProcess()
	p.now = now
	looked := false
	seen := a.Seen
	a.Seen = func() SeenParts { looked = true; return seen() }
	a.newFields(p, model, []byte(body))

	return looked
}

func TestNewFields_OnceAnHour(t *testing.T) {
	ResetForTests()
	t.Cleanup(ResetForTests)
	Configure(&Settings{OnReport: func(*Report) {}})
	l := &looker{r: fieldsRegistry()}
	body, row := reflect.TypeFor[fieldsBody](), reflect.TypeFor[fieldsRow]()
	start := time.Date(2026, 12, 31, 10, 59, 0, 0, time.UTC)

	assert.False(t, l.at(start, "GET", body, maxScan), "too long, which does not use up the look")
	assert.True(t, l.at(start, "GET", body, 0), "the first")
	assert.False(t, l.at(start, "GET", body, 0))
	assert.True(t, l.at(start, "GET", row, 0), "another model")
	assert.True(t, l.at(start, "POST", body, 0), "another endpoint")
	assert.False(t, l.at(start.Add(2*time.Minute), "GET", body, 0), "the next hour of the clock")
	assert.False(t, l.at(start.Add(time.Hour-1), "GET", body, 0))
	assert.True(t, l.at(start.Add(90*time.Minute), "GET", body, 0))
	assert.False(t, l.at(start.Add(2*time.Hour), "GET", body, 0), "the hour is from the last look")
	assert.True(t, l.at(start.Add(150*time.Minute), "GET", body, 0))
	assert.True(t, l.at(start, "GET", body, 0), "a clock that went back")
	waitIdle(t)
}

func TestNewFields_LongestBody(t *testing.T) {
	ResetForTests()
	t.Cleanup(ResetForTests)
	Configure(&Settings{OnReport: func(*Report) {}})
	l := &looker{r: fieldsRegistry()}
	model, now := reflect.TypeFor[fieldsBody](), time.Date(2026, 12, 31, 10, 59, 0, 0, time.UTC)
	const longest = 256<<10 - len(`{"x":1}`)
	assert.False(t, l.at(now, "GET", model, longest+1))
	assert.True(t, l.at(now, "GET", model, longest))
	waitIdle(t)
}

func TestNewFields_ParallelAnswersLookOnce(t *testing.T) {
	ResetForTests()
	t.Cleanup(ResetForTests)
	var reports atomic.Int64
	Configure(&Settings{OnReport: func(*Report) { reports.Add(1) }})
	model, r := reflect.TypeFor[fieldsBody](), fieldsRegistry()
	var looked atomic.Int64
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			// Each answer would give a report of its own.
			body := []string{`{"x":1}`, `{"x":"a"}`, `{"x":[]}`, `{"rows":[{"x":1}]}`}[i%4]
			a := fieldsAnswer(r, model, body)
			seen := a.Seen
			a.Seen = func() SeenParts { looked.Add(1); return seen() }
			a.NewFields(model, []byte(body))
		})
	}
	wg.Wait()
	waitIdle(t)
	assert.EqualValues(t, 1, looked.Load())
	assert.EqualValues(t, 1, reports.Load())
}

// A delivery is looked at after its answer, and one that found the place of the
// one goroutine taken does not count as looked at.
func TestNewFields_OfADelivery(t *testing.T) {
	ResetForTests()
	t.Cleanup(ResetForTests)
	reports := make(chan string, 8)
	Configure(&Settings{Logger: slog.New(slog.DiscardHandler), OnReport: func(r *Report) { reports <- string(r.JSON()) }})
	body := []byte(`{"name":"a","SECRET":1}`)
	d := Delivery{Where: WebhookStatement, Via: Via{KeysFromBank: true}, Models: fieldsRegistry(), Model: reflect.TypeFor[fieldsBody](), Body: body}

	receiving <- struct{}{}
	s := d.Values(fieldsBody{})
	require.NotNil(t, s)
	s.Answered(200)
	<-receiving
	assert.Empty(t, reports)

	s = d.Values(fieldsBody{})
	require.NotNil(t, s)
	clear(body) // the application may change it
	s.Answered(500)
	select {
	case got := <-reports:
		assert.Contains(t, got, `"kind":"new-field"`)
		assert.Contains(t, got, `"answer":500`)
		assert.NotContains(t, got, "SECRET")
	case <-time.After(5 * time.Second):
		t.Fatal("no report")
	}
	WaitForReceivers()
	assert.Nil(t, d.Values(fieldsBody{}), "within the hour")
	d.Body = make([]byte, maxScan+1)
	assert.Nil(t, d.Values(&fieldsRow{}), "too long")
}
