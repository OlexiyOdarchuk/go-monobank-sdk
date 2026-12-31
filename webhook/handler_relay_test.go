package webhook

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/relayseal"
)

// fakeRelay records what the handler gives it.
type fakeRelay struct {
	stopping atomic.Bool
	err      error
	// calls is appended to by Forward; order records Forward and OnEvent.
	mu    sync.Mutex
	calls []*RelayDelivery
	// repeats counts the calls for events processed before.
	repeats int
	order   []string
	onCall  func(*RelayDelivery)
}

func (f *fakeRelay) Stopping() bool { return f.stopping.Load() }

func (*fakeRelay) Sealed(relayseal.Seal) {}

func (f *fakeRelay) Forward(_ context.Context, d *RelayDelivery) error {
	f.mu.Lock()
	f.calls = append(f.calls, d)
	f.order = append(f.order, "relay")
	f.mu.Unlock()
	if f.onCall != nil {
		f.onCall(d)
	}

	return f.err
}

func (f *fakeRelay) ForwardRepeat(context.Context, relayseal.Seal, *RelayDelivery) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.repeats++

	return f.err
}

func (f *fakeRelay) note(s string) {
	f.mu.Lock()
	f.order = append(f.order, s)
	f.mu.Unlock()
}

func (f *fakeRelay) forwarded() []*RelayDelivery {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]*RelayDelivery(nil), f.calls...)
}

// freshBody is a StatementItem event of now, signed with otherPrivKey.
func freshBody(account, id string, at time.Time) string {
	return fmt.Sprintf(`{"type":"StatementItem","data":{"account":%q,"statementItem":{"id":%q,"time":%d,"amount":-100,"currencyCode":980,"mcc":5411,"hold":false}}}`,
		account, id, at.Unix())
}

func freshPOST(t *testing.T, body string) *http.Request {
	t.Helper()
	r := signedPOST(body, signWith(t, otherPrivKey(), body), "k1")
	r.Header.Set("X-Mono-Relay-Hops", "1")

	return r
}

func relayKeys() KeyProvider {
	return funcKeyProvider(func(context.Context) (*bank.ServerKey, error) {
		return &bank.ServerKey{ID: "k1", PubKey: &otherPrivKey().PublicKey}, nil
	})
}

func newRelayHandler(t *testing.T, opts Options) *Handler {
	t.Helper()
	opts.Keys = relayKeys()
	if opts.OnEvent == nil {
		opts.OnEvent = func(context.Context, *Response) error { return nil }
	}
	h, err := NewHandler(context.Background(), opts)
	require.NoError(t, err)

	return h
}

func serve(h http.Handler, r *http.Request) int {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w.Code
}

func TestHandler_RelayGetsTheVerifiedRequestBeforeOnEvent(t *testing.T) {
	rl := &fakeRelay{}
	var events int
	h := newRelayHandler(t, Options{
		Relay: rl,
		Dedup: NewMemoryDeduper(16),
		OnEvent: func(context.Context, *Response) error {
			events++
			rl.note("event")

			return nil
		},
	})
	body := freshBody("acc", "tx1", time.Now())
	before := time.Now()
	req := freshPOST(t, body)
	require.Equal(t, http.StatusOK, serve(h, req))

	calls := rl.forwarded()
	require.Len(t, calls, 1)
	d := calls[0]
	assert.Equal(t, body, string(d.Body))
	assert.Equal(t, req.Header.Get("X-Sign"), d.Header.Get("X-Sign"))
	assert.Equal(t, "k1", d.Header.Get("X-Key-Id"))
	assert.Equal(t, "1", d.Header.Get("X-Mono-Relay-Hops"))
	require.NotNil(t, d.Event)
	assert.Equal(t, "tx1", d.Event.Data.Transaction.ID)
	assert.False(t, d.Arrived.Before(before))
	assert.Equal(t, []string{"relay", "event"}, rl.order)

	// A duplicate the deduper recognises is marked as one.
	require.Equal(t, http.StatusOK, serve(h, freshPOST(t, body)))
	assert.Len(t, rl.forwarded(), 1)
	assert.Equal(t, 1, rl.repeats)
	assert.Equal(t, 1, events)

	// Forged: never passed on.
	forged := signedPOST(body, signWith(t, otherPrivKey(), body+" "), "k1")
	assert.Equal(t, http.StatusUnauthorized, serve(h, forged))
	assert.Len(t, rl.forwarded(), 1)
	assert.Equal(t, 1, rl.repeats)
}

func TestHandler_RelayFailureIsNotAcknowledged(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code int
	}{
		{"record down", &relayseal.Temporary{Err: errors.New("store down")}, http.StatusServiceUnavailable},
		{"waiting for the same event", &relayseal.Temporary{Err: fmt.Errorf("relay: wait for a concurrent delivery of the same event: %w", context.DeadlineExceeded)}, http.StatusServiceUnavailable},
		{"unknown error", errors.New("unexpected relay error"), http.StatusInternalServerError},
		{"a context error without the marker", fmt.Errorf("relay: %w", context.DeadlineExceeded), http.StatusInternalServerError},
		{"stopping", fmt.Errorf("relay: %w", ErrShuttingDown), http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rl := &fakeRelay{err: tc.err}
			var events int
			var log errLog
			h := newRelayHandler(t, Options{
				Relay:        rl,
				DedupContext: memoryContextDeduper{NewMemoryDeduper(16)},
				OnError:      log.add,
				OnEvent:      func(context.Context, *Response) error { events++; return nil },
			})
			body := freshBody("acc", "tx1", time.Now())
			assert.Equal(t, tc.code, serve(h, freshPOST(t, body)))
			assert.Zero(t, events)
			require.NotEmpty(t, log.all())
			assert.ErrorIs(t, log.all()[0], tc.err)

			// The id was not recorded: the redelivery is processed.
			rl.err = nil
			assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, body)))
			assert.Equal(t, 1, events)
		})
	}
}

// memoryContextDeduper is a ContextDeduper over a MemoryDeduper.
type memoryContextDeduper struct{ d *MemoryDeduper }

func (m memoryContextDeduper) Has(_ context.Context, id string) (bool, error) {
	return m.d.Has(id), nil
}

func (m memoryContextDeduper) Add(_ context.Context, id string) error {
	m.d.Add(id)

	return nil
}

func TestHandler_RelayStoppingAnswers503(t *testing.T) {
	rl := &fakeRelay{}
	rl.stopping.Store(true)
	var events int
	h := newRelayHandler(t, Options{
		Relay:   rl,
		OnEvent: func(context.Context, *Response) error { events++; return nil },
	})
	assert.Equal(t, http.StatusServiceUnavailable, serve(h, freshPOST(t, freshBody("acc", "tx1", time.Now()))))
	assert.Equal(t, http.StatusServiceUnavailable, serve(h, validPOST()), "before the signature is checked")
	assert.Empty(t, rl.forwarded())
	assert.Zero(t, events)
	// The bank's validation GET still gets 200.
	assert.Equal(t, http.StatusOK, serve(h, httptest.NewRequest(http.MethodGet, "/webhook", nil)))
}

func TestHandler_RelaySeesUnknownTypesAndOtherAccounts(t *testing.T) {
	rl := &fakeRelay{}
	var unknown, other int
	h := newRelayHandler(t, Options{
		Relay:          rl,
		Accounts:       []string{"mine"},
		OnUnknownType:  func(context.Context, []byte) { unknown++; rl.note("unknown") },
		OnOtherAccount: func(context.Context, *Response) { other++; rl.note("other") },
		OnEvent:        func(context.Context, *Response) error { t.Error("OnEvent called"); return nil },
	})
	future := fmt.Sprintf(`{"type":"Future","data":{"time":%d}}`, time.Now().Unix())
	assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, future)))
	assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, freshBody("theirs", "tx1", time.Now()))))

	calls := rl.forwarded()
	require.Len(t, calls, 2)
	assert.Nil(t, calls[0].Event, "an unknown type has no parsed event")
	assert.Equal(t, future, string(calls[0].Body))
	assert.Equal(t, "theirs", calls[1].Event.Data.AccountID)
	assert.Equal(t, []string{"relay", "unknown", "relay", "other"}, rl.order)

	// A failing relay is answered with an error for these too.
	rl.err = errors.New("store down")
	another := strings.Replace(future, "Future", "Future2", 1)
	assert.Equal(t, http.StatusInternalServerError, serve(h, freshPOST(t, another)))
	assert.Equal(t, 1, unknown)
	assert.Equal(t, 1, other)
}

func TestHandler_MaxEventAge(t *testing.T) {
	old := time.Now().Add(-25 * time.Hour)
	for _, tc := range []struct {
		name  string
		relay bool
		age   time.Duration
		body  string
		stale bool
	}{
		{"relay turns it on", true, 0, freshBody("acc", "tx1", old), true},
		{"fresh with relay", true, 0, freshBody("acc", "tx1", time.Now().Add(-23*time.Hour)), false},
		{"off without relay", false, 0, freshBody("acc", "tx1", old), false},
		{"negative is off", false, -time.Hour, freshBody("acc", "tx1", old), false},
		{"set without relay", false, time.Hour, freshBody("acc", "tx1", time.Now().Add(-2*time.Hour)), true},
		{"set with relay", true, 48 * time.Hour, freshBody("acc", "tx1", old), false},
		{"unknown type, statementItem.time", true, 0,
			fmt.Sprintf(`{"type":"Future","data":{"statementItem":{"time":%d}}}`, old.Unix()), true},
		{"unknown type, data.time", true, 0, fmt.Sprintf(`{"type":"Future","data":{"time":%d}}`, old.Unix()), true},
		{"unknown type without a time", true, 0, `{"type":"Future","data":{}}`, false},
		{"no time", true, 0, `{"type":"StatementItem","data":{"account":"a","statementItem":{"id":"x"}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rl := &fakeRelay{}
			var events int
			var log errLog
			opts := Options{
				MaxEventAge: tc.age,
				OnError:     log.add,
				OnEvent:     func(context.Context, *Response) error { events++; return nil },
			}
			if tc.relay {
				opts.Relay = rl
			}
			h := newRelayHandler(t, opts)
			assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, tc.body)))
			stale := false
			for _, err := range log.all() {
				stale = stale || errors.Is(err, ErrEventTooOld)
			}
			assert.Equal(t, tc.stale, stale)
			if tc.stale {
				assert.Empty(t, rl.forwarded())
				assert.Zero(t, events)
			}
		})
	}
}

func TestRelayDeliveryHidesTheBody(t *testing.T) {
	body := freshBody("secret-account", "secret-tx", time.Now())
	event, err := Parse([]byte(body))
	require.NoError(t, err)
	d := &RelayDelivery{
		Header:  http.Header{"X-Sign": {"secret-sign"}},
		Body:    []byte(body),
		Event:   event,
		Arrived: time.Unix(0, 0).UTC(),
	}
	for _, s := range []string{fmt.Sprint(d), fmt.Sprintf("%+v", d), fmt.Sprintf("%#v", d), fmt.Sprintf("%s", d)} {
		for _, secret := range []string{"secret-account", "secret-tx", "secret-sign", "amount"} {
			assert.NotContains(t, s, secret)
		}
		assert.True(t, strings.Contains(s, "StatementItem"), s)
	}
	// A value, and a struct holding one, print the same way.
	type wrapper struct{ D RelayDelivery }
	for _, s := range []string{fmt.Sprint(*d), fmt.Sprintf("%+v", *d), fmt.Sprintf("%v", wrapper{*d}),
		fmt.Sprintf("%+v", wrapper{*d}), fmt.Sprintf("%v", []RelayDelivery{*d})} {
		for _, secret := range []string{"secret-account", "secret-tx", "secret-sign", "amount"} {
			assert.NotContains(t, s, secret)
		}
	}
	var buf strings.Builder
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "d", *d)
	assert.NotContains(t, buf.String(), "secret")
	var nilDelivery *RelayDelivery
	assert.NotPanics(t, func() { _ = fmt.Sprint(nilDelivery) })
}

// A panicking OnError on a path the relay adds is called once and does
// not change the answer to the bank.
func TestHandler_RelayPathsSurviveAPanickingOnError(t *testing.T) {
	rl := &fakeRelay{}
	var calls int
	h := newRelayHandler(t, Options{
		Relay:   rl,
		OnError: func(error) { calls++; panic("hook") },
	})
	for _, tc := range []struct {
		name  string
		setup func()
		body  string
		want  int
	}{
		{"too old", func() {}, freshBody("acc", "old", time.Now().Add(-25*time.Hour)), http.StatusOK},
		{"relay error", func() { rl.err = errors.New("store down") }, freshBody("acc", "tx1", time.Now()), http.StatusInternalServerError},
		{"record down", func() { rl.err = &relayseal.Temporary{Err: errors.New("store down")} }, freshBody("acc", "tx4", time.Now()), http.StatusServiceUnavailable},
		{"relay shutting down", func() { rl.err = ErrShuttingDown }, freshBody("acc", "tx2", time.Now()), http.StatusServiceUnavailable},
		{"stopping", func() { rl.err = nil; rl.stopping.Store(true) }, freshBody("acc", "tx3", time.Now()), http.StatusServiceUnavailable},
	} {
		calls = 0
		tc.setup()
		w := httptest.NewRecorder()
		require.NotPanics(t, func() { h.ServeHTTP(w, freshPOST(t, tc.body)) }, tc.name)
		assert.Equal(t, tc.want, w.Code, tc.name)
		assert.Equal(t, 1, calls, tc.name)
	}
}

// A relay whose record store is down fails Forward with an error the handler
// answers 503, a temporary failure, with the body and headers the 500 had
// (the same text, as for any other error of Forward). It does so wherever
// the handler calls Forward, and then runs nothing of the caller's and
// reports once.
func TestHandler_RelayStoreFailureAnswer(t *testing.T) {
	temporary := &relayseal.Temporary{Err: errors.New("store down")}
	plain := errors.New("unexpected relay error")
	unknown := fmt.Sprintf(`{"type":"Other","data":{"time":%d}}`, time.Now().Unix())
	refused := fmt.Sprintf(`{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"x","time":%d,"amount":1.5}}}`,
		time.Now().Unix())
	for _, tc := range []struct {
		name string
		opts Options
		body string
	}{
		{"after the id is claimed", Options{}, freshBody("acc", "tx1", time.Now())},
		{"without a deduper", Options{NoDedup: true}, freshBody("acc", "tx1", time.Now())},
		{"a body the parser refuses", Options{}, refused},
		{"an event of an unknown type", Options{}, unknown},
		{"an event of another account", Options{Accounts: []string{"mine"}}, freshBody("acc", "tx1", time.Now())},
		{"a body the parser refuses, of another account", Options{Accounts: []string{"mine"}}, refused},
	} {
		for _, err := range []error{temporary, plain} {
			t.Run(tc.name+"/"+err.Error(), func(t *testing.T) {
				var log errLog
				var ran atomic.Int32
				opts := tc.opts
				opts.Relay = &fakeRelay{err: err}
				opts.OnError = log.add
				opts.OnEvent = func(context.Context, *Response) error { ran.Add(1); return nil }
				opts.OnUnparsed = func(context.Context, *Unparsed) error { ran.Add(1); return nil }
				opts.OnOtherAccount = func(context.Context, *Response) { ran.Add(1) }
				opts.OnUnknownType = func(context.Context, []byte) { ran.Add(1) }
				h := newRelayHandler(t, opts)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, freshPOST(t, tc.body))
				want := http.StatusInternalServerError
				if err == temporary {
					want = http.StatusServiceUnavailable
				}
				assert.Equal(t, want, w.Code)
				assert.Equal(t, "relay failed\n", w.Body.String())
				assert.Equal(t, http.Header{
					"Content-Type":           {"text/plain; charset=utf-8"},
					"X-Content-Type-Options": {"nosniff"},
				}, w.Header())
				assert.Zero(t, ran.Load(), "a function of the caller ran")
				reported := log.all()
				require.Len(t, reported, 1)
				assert.ErrorIs(t, reported[0], err)
			})
		}
	}
}

// The age of an event the SDK cannot parse is read from its body however
// broken the values beside the time are.
func TestHandler_AgeOfUnparsedEventsDespiteBrokenValues(t *testing.T) {
	rl := &fakeRelay{}
	h := newRelayHandler(t, Options{Relay: rl})
	deep := strings.Repeat(`[`, 5000) + strings.Repeat(`]`, 5000)
	old := time.Now().Add(-25 * time.Hour).Unix()
	for i, junk := range []string{"\"\xff\"", `"\ud800"`, `1e400`, deep} {
		for _, shape := range []string{
			`{"type":"StatementItem","x":%[1]s,"data":{"account":%[1]s,"statementItem":{"id":"%[3]d","time":%[2]d,"amount":1.5}}}`,
			`{"type":"Other","data":{"y":%[1]s,"time":%[2]d}}`,
		} {
			body := fmt.Sprintf(shape, junk, old, i)
			code := serve(h, freshPOST(t, body))
			assert.Equal(t, http.StatusOK, code)
		}
	}
	assert.Empty(t, rl.forwarded(), "a stale event is not relayed")

	// The same, fresh, is relayed.
	body := fmt.Sprintf(`{"type":"Other","data":{"y":"\ud800","time":%d}}`, time.Now().Unix())
	assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, body)))
	assert.Len(t, rl.forwarded(), 1)
}

func TestHandler_RelaySeesSignedBodiesParseRefuses(t *testing.T) {
	rl := &fakeRelay{}
	var log errLog
	h := newRelayHandler(t, Options{
		Relay:   rl,
		OnError: log.add,
		OnEvent: func(context.Context, *Response) error { t.Error("OnEvent called"); return nil },
	})
	unparsed := func(at time.Time) string {
		return fmt.Sprintf(`{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"x","time":%d,"amount":1.5}}}`,
			at.Unix())
	}
	body := unparsed(time.Now())
	_, err := Parse([]byte(body))
	require.Error(t, err)

	assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, body)), "the bank's answer is as without a relay")
	calls := rl.forwarded()
	require.Len(t, calls, 1)
	assert.Nil(t, calls[0].Event)
	assert.Equal(t, body, string(calls[0].Body))

	// Too old: not relayed, answered 200 like any stale event.
	assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, unparsed(time.Now().Add(-25*time.Hour)))))
	assert.Len(t, rl.forwarded(), 1)

	// Forged: not relayed.
	forged := signedPOST(body, signWith(t, otherPrivKey(), body+" "), "k1")
	assert.Equal(t, http.StatusUnauthorized, serve(h, forged))
	assert.Len(t, rl.forwarded(), 1)

	// The relay cannot take a new one: the bank delivers it again.
	rl.err = errors.New("store down")
	assert.Equal(t, http.StatusInternalServerError,
		serve(h, freshPOST(t, unparsed(time.Now().Add(-time.Minute)))))
}
