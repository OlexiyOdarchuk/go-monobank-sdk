package undoc_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

type delivered struct {
	Type   string      `json:"type"`
	Status accountType `json:"state"`
	ID     string      `json:"id"`
}

func delivery(body string) undoc.Delivery {
	return undoc.Delivery{
		Where: undoc.WebhookAcquiring, Via: undoc.Via{KeysFromBank: true}, Models: registry(),
		Header: header("Content-Type", "application/json"), Model: reflect.TypeFor[delivered](), Body: []byte(body),
	}
}

func answering(status int) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		if status == 0 {
			_, _ = w.Write([]byte("x"))

			return
		}
		w.WriteHeader(status)
	}
}

// sights are the ways a receiver looks at a delivery, each with something
// to see.
func sights() map[string]*undoc.Sighting {
	return map[string]*undoc.Sighting{
		"value":    delivery(`{"state":"newCard"}`).Values(delivered{Status: "newCard"}),
		"type":     delivery(`{"type":"New"}`).UnknownType("New", undoc.Answered200ToOnUnknownType),
		"unparsed": delivery(`{"id":5}`).Unparsed(),
		"raw":      delivery(`{"id":5}`).Raw(),
	}
}

func captureInto(t *testing.T, got *[]*undoc.Report) {
	t.Helper()
	fresh(t)
	stop, ok := undoc.Capture(func(r *undoc.Report) { *got = append(*got, r) })
	require.True(t, ok)
	t.Cleanup(stop)
}

func TestSighting_ActionByAnswer(t *testing.T) {
	const none = ""
	for name, want := range map[string]map[int]string{
		"value": {0: "decoded-as-unknown", 200: "decoded-as-unknown", 400: "decoded-as-unknown", 500: "decoded-as-unknown", 503: none, 408: none},
		"type":  {200: "answered-200-to-OnUnknownType", 400: none, 500: none, 503: none},
		"unparsed": {
			0: "answered-200-to-OnUnparsed", 200: "answered-200-to-OnUnparsed", 400: "answered-400", 500: "answered-500", 503: none, 401: none,
		},
		"raw": {200: "passed-raw-to-OnRequest", 500: "passed-raw-to-OnRequest", 503: none},
	} {
		for status, action := range want {
			t.Run(name+" "+strconv.Itoa(status), func(t *testing.T) {
				var got []*undoc.Report
				captureInto(t, &got)
				w := httptest.NewRecorder()
				sights()[name].Serve(w, answering(status))
				if status == 0 {
					status = 200
					assert.Equal(t, "x", w.Body.String())
				}
				assert.Equal(t, status, w.Code)
				if action == none {
					assert.Empty(t, got)

					return
				}
				require.Len(t, got, 1)
				js := string(got[0].JSON())
				assert.Contains(t, js, `"action":"`+action+`"`)
				assert.Contains(t, js, `"webhook":{"signature":"valid","answer":`+strconv.Itoa(status)+`}`)
				assert.Contains(t, js, `"request":null`)
			})
		}
	}
}

func TestDelivery_NothingToSee(t *testing.T) {
	fresh(t)
	before := undoc.StateForTests()
	assert.Nil(t, delivery(`{}`).Values(delivered{}))
	assert.Nil(t, delivery(`{}`).Values(delivered{Status: accountBlack}))
	for _, blank := range []string{"", " \t"} {
		assert.Nil(t, delivery(`{}`).UnknownType(blank, undoc.Answered200ToOnUnknownType))
	}
	for _, body := range []string{`{}`, `null`, `{"id":null}`, `{"id":"a","id":"b"}`, `{"new":1}`} {
		assert.Nil(t, delivery(body).Unparsed(), body)
	}
	assert.Equal(t, before, undoc.StateForTests())

	// Without a sighting the handler gets the writer itself.
	w := httptest.NewRecorder()
	(*undoc.Sighting)(nil).Serve(w, func(got http.ResponseWriter) { assert.Same(t, w, got) })
	(*undoc.Sighting)(nil).Answered(200)
}

// Looking marks nothing: only an answer does.
func TestDelivery_LooksWithoutATrace(t *testing.T) {
	fresh(t)
	before := undoc.StateForTests()
	for name, s := range sights() {
		require.NotNil(t, s, name)
		s.Answered(503)
	}
	undoc.WaitForReceivers()
	assert.Equal(t, before, undoc.StateForTests())
	assert.PanicsWithValue(t, "app", func() {
		sights()["value"].Serve(httptest.NewRecorder(), func(http.ResponseWriter) { panic("app") })
	})
	assert.Equal(t, before, undoc.StateForTests())
}

// The application gets the same body and event, and may change them.
func TestSighting_KeepsACopy(t *testing.T) {
	var got []*undoc.Report
	captureInto(t, &got)
	d := delivery(`{"state":"newCard","id":"1"}`)
	v := &delivered{Status: "newCard"}
	d.Values(v).Serve(httptest.NewRecorder(), func(w http.ResponseWriter) {
		v.Status = "SECRET"
		copy(d.Body, strings.Repeat("9", len(d.Body)))
		d.Header.Set("Content-Type", "text/plain")
		w.WriteHeader(200)
	})
	require.Len(t, got, 1)
	assert.Contains(t, got[0].Reason(), `state was "newCard"`)
	assert.Contains(t, string(got[0].JSON()), `"body":{"state":"string","id":"string"}`)
	assert.Contains(t, string(got[0].JSON()), `"contentType":"application/json"`)
}

func TestDelivery_RepeatIsPassedOver(t *testing.T) {
	fresh(t)
	for name := range sights() {
		if s := sights()[name]; s != nil {
			s.Answered(200)
		}
		undoc.WaitForReceivers()
	}
	built := undoc.Built()
	assert.Nil(t, sights()["value"])
	assert.Nil(t, sights()["type"])
	for _, s := range sights() {
		s.Answered(200)
		undoc.WaitForReceivers()
	}
	assert.Equal(t, built, undoc.Built())
}

// A logger that hangs, panics or ends its goroutine is the application's:
// the answer does not wait for it.
func TestSighting_LoggerNeverHoldsTheAnswer(t *testing.T) {
	release := make(chan struct{})
	for name, log := range map[string]func(){
		"hangs": func() { <-release }, "panics": func() { panic("log") }, "ends the goroutine": runtime.Goexit,
	} {
		t.Run(name, func(t *testing.T) {
			fresh(t)
			entered := make(chan struct{}, 1)
			undoc.Configure(&undoc.Settings{Logger: slog.New(logHook{func() { entered <- struct{}{}; log() }})})
			done := make(chan struct{})
			go func() {
				defer close(done)
				sights()["value"].Serve(httptest.NewRecorder(), answering(200))
				if name == "hangs" { // the place is taken: dropped, not waited for
					sights()["raw"].Serve(httptest.NewRecorder(), answering(200))
				}
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Error("the answer waits for the logger")
			}
			select {
			case <-entered:
			case <-time.After(10 * time.Second):
				t.Error("nothing was logged")
			}
			if name == "hangs" {
				close(release)
			}
			undoc.WaitForReceivers()
			<-done
		})
	}
}

func TestDelivery_Stopped(t *testing.T) {
	fresh(t)
	s := sights()
	undoc.Guard(silent, func() { panic("x") })
	before := undoc.StateForTests()
	for _, s := range s {
		s.Serve(httptest.NewRecorder(), answering(200))
	}
	undoc.WaitForReceivers()
	for name, s := range sights() {
		assert.Nil(t, s, name)
	}
	assert.Equal(t, before, undoc.StateForTests())
}

// logHook is a handler that runs a function of the test for each record.
type logHook struct{ do func() }

func (logHook) Enabled(context.Context, slog.Level) bool { return true }
func (h logHook) Handle(context.Context, slog.Record) error {
	h.do()

	return nil
}
func (h logHook) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h logHook) WithGroup(string) slog.Handler      { return h }
