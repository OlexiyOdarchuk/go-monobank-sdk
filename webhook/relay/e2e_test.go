package relay

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/useragent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// bankKey stands in for the bank's signing key.
var bankKey = sync.OnceValue(func() *ecdsa.PrivateKey {
	seed := sha256.Sum256([]byte("relay test bank key"))

	return secp256k1.PrivKeyFromBytes(seed[:]).ToECDSA()
})

type bankKeys struct{}

func (bankKeys) ServerKey(context.Context) (*bank.ServerKey, error) {
	return &bank.ServerKey{ID: "bank-key", PubKey: &bankKey().PublicKey}, nil
}

func bankSign(t *testing.T, body string) string {
	t.Helper()
	digest := sha256.Sum256([]byte(body))
	der, err := ecdsa.SignASN1(rand.Reader, bankKey(), digest[:])
	require.NoError(t, err)

	return base64.StdEncoding.EncodeToString(der)
}

// fromBank is the bank's POST of body.
func fromBank(t *testing.T, body string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/mono/hook", strings.NewReader(body))
	r.Header.Set("X-Sign", bankSign(t, body))
	r.Header.Set("X-Key-Id", "bank-key")

	return r
}

// receiver is a target: a webhook.Handler of its own, checking the
// bank's signature, that also keeps the requests it got.
type receiver struct {
	srv *httptest.Server

	mu      sync.Mutex
	events  []*webhook.Response
	headers []http.Header
	bodies  []string
	codes   []int
}

func newReceiver(t *testing.T) *receiver {
	t.Helper()
	rc := &receiver{}
	h, err := webhook.NewHandler(context.Background(), webhook.Options{
		Keys:        bankKeys{},
		MaxEventAge: time.Hour,
		OnEvent: func(_ context.Context, e *webhook.Response) error {
			rc.mu.Lock()
			rc.events = append(rc.events, e)
			rc.mu.Unlock()
			return nil
		},
	})
	require.NoError(t, err)
	rc.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		rc.mu.Lock()
		rc.headers = append(rc.headers, r.Header.Clone())
		rc.bodies = append(rc.bodies, string(body))
		rc.codes = append(rc.codes, rec.Code)
		rc.mu.Unlock()
		w.WriteHeader(rec.Code)
	}))
	t.Cleanup(rc.srv.Close)

	return rc
}

func (rc *receiver) count() int {
	rc.mu.Lock()
	defer rc.mu.Unlock()

	return len(rc.bodies)
}

func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// relayHandler is a webhook.Handler with a relay to targets.
func relayHandler(t *testing.T, onEvent func(context.Context, *webhook.Response) error, targets ...Target) (*webhook.Handler, *Relay) {
	t.Helper()
	r, err := New(Options{Targets: targets, AnyAccount: true})
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	if onEvent == nil {
		onEvent = func(context.Context, *webhook.Response) error { return nil }
	}
	h, err := webhook.NewHandler(context.Background(), webhook.Options{
		Keys:         bankKeys{},
		OnEvent:      onEvent,
		DedupContext: memoryRecord{webhook.NewMemoryDeduper(64)},
		Relay:        r,
	})
	require.NoError(t, err)

	return h, r
}

type memoryRecord struct{ d *webhook.MemoryDeduper }

func (m memoryRecord) Has(_ context.Context, k string) (bool, error) { return m.d.Has(k), nil }
func (m memoryRecord) Add(_ context.Context, k string) error         { m.d.Add(k); return nil }

func serveBank(h http.Handler, r *http.Request) int {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w.Code
}

func TestTargetGetsTheBanksRequestByteForByteAndVerifiesIt(t *testing.T) {
	rc := newReceiver(t)
	h, r := relayHandler(t, nil, Target{URL: rc.srv.URL + "/secret/hook"})
	body := stmt("acc", "tx1", -12345)
	in := fromBank(t, body)
	require.Equal(t, http.StatusOK, serveBank(h, in))
	eventually(t, func() bool { return r.Targets()[0].Delivered == 1 })

	rc.mu.Lock()
	defer rc.mu.Unlock()
	require.Len(t, rc.bodies, 1)
	assert.Equal(t, body, rc.bodies[0])
	assert.Equal(t, http.StatusOK, rc.codes[0], "the target verified the bank's signature")
	require.Len(t, rc.events, 1)
	assert.Equal(t, "tx1", rc.events[0].Data.Transaction.ID)
	got := rc.headers[0]
	assert.Equal(t, in.Header.Get("X-Sign"), got.Get("X-Sign"))
	assert.Equal(t, "bank-key", got.Get("X-Key-Id"))
	assert.Equal(t, "1", got.Get(HopsHeader))
	assert.Equal(t, "application/json", got.Get("Content-Type"))
	assert.Equal(t, "monobank-relay/"+useragent.Version(), got.Get("User-Agent"))
	names := make([]string, 0, len(got))
	for k := range got {
		names = append(names, k)
	}
	assert.ElementsMatch(t, []string{"Content-Type", "Content-Length", "User-Agent", "X-Sign", "X-Key-Id", HopsHeader}, names)
}

func TestRedeliveryAfterAFailedHandlerIsProcessedButNotRelayedAgain(t *testing.T) {
	rc := newReceiver(t)
	var calls atomic.Int32
	h, r := relayHandler(t, func(context.Context, *webhook.Response) error {
		if calls.Add(1) < 3 {
			return errors.New("database down")
		}
		return nil
	}, Target{URL: rc.srv.URL})
	body := stmt("acc", "tx1", -1)
	assert.Equal(t, http.StatusInternalServerError, serveBank(h, fromBank(t, body)))
	assert.Equal(t, http.StatusInternalServerError, serveBank(h, fromBank(t, body)))
	assert.Equal(t, http.StatusOK, serveBank(h, fromBank(t, body)))
	assert.Equal(t, http.StatusOK, serveBank(h, fromBank(t, body)), "a duplicate")
	assert.Equal(t, int32(3), calls.Load())
	eventually(t, func() bool { return r.Targets()[0].Delivered == 1 })
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, 1, rc.count())
}

// A record store that is down is a temporary failure: the bank gets 503, not
// 500, with OnEvent not called, and once the store is back the redelivery is
// processed and relayed, once.
func TestRecordDownIsAnsweredWith503AndTheRedeliveryIsRelayed(t *testing.T) {
	rc := newReceiver(t)
	record := &fakeRecord{hasErr: errors.New("store down")}
	var reported errs
	r, err := New(Options{Targets: []Target{{URL: rc.srv.URL}}, AnyAccount: true, Record: record, OnError: reported.add})
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	var calls atomic.Int32
	h, err := webhook.NewHandler(context.Background(), webhook.Options{
		Keys:    bankKeys{},
		OnEvent: func(context.Context, *webhook.Response) error { calls.Add(1); return nil },
		Relay:   r,
	})
	require.NoError(t, err)
	body := stmt("acc", "tx1", -1)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, fromBank(t, body))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Equal(t, "relay failed\n", w.Body.String())
	assert.Zero(t, calls.Load())

	record.hasErr = nil
	assert.Equal(t, http.StatusOK, serveBank(h, fromBank(t, body)))
	assert.Equal(t, http.StatusOK, serveBank(h, fromBank(t, body)), "a duplicate")
	assert.Equal(t, int32(1), calls.Load())
	eventually(t, func() bool { return r.Targets()[0].Delivered == 1 })
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, 1, rc.count())
}

// stuckRecord is a Record whose Has holds until release is closed. With
// honorContext it also returns when its context ends; without it ignores the
// context, as a store that does not take one would.
type stuckRecord struct {
	entered      chan struct{} // closed by the first Has
	release      chan struct{}
	honorContext bool
	once         sync.Once
}

func newStuckRecord(honorContext bool) *stuckRecord {
	return &stuckRecord{entered: make(chan struct{}), release: make(chan struct{}), honorContext: honorContext}
}

func (s *stuckRecord) Has(ctx context.Context, _ string) (bool, error) {
	s.once.Do(func() { close(s.entered) })
	if s.honorContext {
		select {
		case <-s.release:
		case <-ctx.Done():
			return false, ctx.Err()
		}

		return false, nil
	}
	<-s.release

	return false, nil
}

func (*stuckRecord) Add(context.Context, string) error { return nil }

// lockWaitHandler is a handler over r with NoDedup and the given EventTimeout.
// With the record of r held by a delivery, a second delivery of the same event
// through it waits inside Forward.
func lockWaitHandler(t *testing.T, r *Relay, eventTimeout time.Duration, onError func(error)) *webhook.Handler {
	t.Helper()
	h, err := webhook.NewHandler(context.Background(), webhook.Options{
		Keys:         bankKeys{},
		OnEvent:      func(context.Context, *webhook.Response) error { return nil },
		Relay:        r,
		NoDedup:      true,
		EventTimeout: eventTimeout,
		OnError:      onError,
	})
	require.NoError(t, err)

	return h
}

// When 3 s have passed since a delivery arrived and a concurrent one of the
// same event is still in the record's store, the bank gets 503, a temporary
// failure, with the text and headers a 500 has. EventTimeout, 1 s here, ends
// neither wait. The store ignores its context, so the first delivery finishes
// with 200 once the store answers, and the event is queued once.
//
// The test runs on the fake clock of a bubble, and nothing in it waits for the
// scheduler.
func TestWaitForTheSameEventIsAnsweredWith503(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(ok200)}
		record := newStuckRecord(false)
		r := newRelay(t, Options{Record: record}, l)
		t.Cleanup(func() { shutdownNow(t, r) })
		var reported errs
		h := lockWaitHandler(t, r, time.Second, reported.add)
		body := stmt("acc", "tx1", -1)

		firstReq, secondReq := fromBank(t, body), fromBank(t, body)
		first := make(chan int)
		go func() { first <- serveBank(h, firstReq) }()
		<-record.entered
		start := time.Now()
		second := httptest.NewRecorder()
		h.ServeHTTP(second, secondReq)

		assert.Equal(t, 3*time.Second, time.Since(start))
		assert.Equal(t, http.StatusServiceUnavailable, second.Code)
		assert.Equal(t, "relay failed\n", second.Body.String())
		assert.Equal(t, http.Header{
			"Content-Type":           {"text/plain; charset=utf-8"},
			"X-Content-Type-Options": {"nosniff"},
		}, second.Header())
		assert.Contains(t, reported.text(),
			"relay: wait for a concurrent delivery of the same event: it was still being processed 3 s after this one arrived")
		assert.Zero(t, l.count(), "nothing is queued while the first delivery is in the store")

		close(record.release)
		assert.Equal(t, http.StatusOK, <-first)
		synctest.Wait()
		assert.Equal(t, 1, l.count())
	})
}

// A record's store that does not answer within 2 s: both deliveries get 503,
// the second after it waited for the first, and nothing is queued.
func TestRecordThatHangsIsAnsweredWith503(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(ok200)}
		record := newStuckRecord(true)
		r := newRelay(t, Options{Record: record}, l)
		t.Cleanup(func() { shutdownNow(t, r) })
		var reported errs
		h := lockWaitHandler(t, r, time.Second, reported.add)
		body := stmt("acc", "tx1", -1)

		firstReq, secondReq := fromBank(t, body), fromBank(t, body)
		start := time.Now()
		type answer struct {
			status int
			after  time.Duration
		}
		first := make(chan answer, 1)
		go func() { first <- answer{serveBank(h, firstReq), time.Since(start)} }()
		<-record.entered
		assert.Equal(t, http.StatusServiceUnavailable, serveBank(h, secondReq))
		assert.Equal(t, 4*time.Second, time.Since(start))
		assert.Equal(t, answer{http.StatusServiceUnavailable, 2 * time.Second}, <-first)
		assert.Contains(t, reported.text(), "relay: record check: context deadline exceeded")
		assert.Zero(t, l.count())
	})
}

// The bank hanging up while the record's store is asked does not stop the
// event: it is queued and processed.
func TestBankHangingUpDuringTheRecordCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(ok200)}
		record := newStuckRecord(true)
		r := newRelay(t, Options{Record: record}, l)
		t.Cleanup(func() { shutdownNow(t, r) })
		var reported errs
		h := lockWaitHandler(t, r, time.Second, reported.add)
		ctx, hangUp := context.WithCancel(t.Context())
		req := fromBank(t, stmt("acc", "tx1", -1)).WithContext(ctx)
		answered := make(chan int, 1)
		go func() { answered <- serveBank(h, req) }()
		<-record.entered
		hangUp()
		synctest.Wait()
		close(record.release)
		assert.Equal(t, http.StatusOK, <-answered)
		synctest.Wait()
		assert.Equal(t, 1, l.count())
		assert.Empty(t, reported.text())
	})
}

// A panic in the handler's OnError, called for the failed wait, does not reach
// the bank: the answer stays 503.
func TestWaitForTheSameEventWithAPanickingOnErrorIsStill503(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(ok200)}
		record := newStuckRecord(false)
		r := newRelay(t, Options{Record: record}, l)
		t.Cleanup(func() { shutdownNow(t, r) })
		var calls atomic.Int32
		// One handler for both deliveries: the store ignores the context, so
		// the first one stays in it until the test releases it, whatever its
		// own context does.
		h := lockWaitHandler(t, r, time.Second, func(error) {
			calls.Add(1)
			panic("OnError failed")
		})
		body := stmt("acc", "tx1", -1)

		firstReq, secondReq := fromBank(t, body), fromBank(t, body)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = serveBank(h, firstReq)
		}()
		<-record.entered
		second := httptest.NewRecorder()
		require.NotPanics(t, func() { h.ServeHTTP(second, secondReq) })
		close(record.release)
		<-done

		assert.Equal(t, http.StatusServiceUnavailable, second.Code)
		assert.Equal(t, "relay failed\n", second.Body.String())
		assert.Equal(t, int32(1), calls.Load(), "OnError was called for the wait")
	})
}

// A signed event the SDK cannot parse: OnUnparsed fails once, the bank's
// retry runs it again, and the target gets the body once.
func TestUnparsedRedeliveryIsProcessedButNotRelayedAgain(t *testing.T) {
	rc := newReceiver(t)
	r, err := New(Options{Targets: []Target{{URL: rc.srv.URL}}, AnyAccount: true})
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	var calls atomic.Int32
	h, err := webhook.NewHandler(context.Background(), webhook.Options{
		Keys: bankKeys{},
		OnEvent: func(context.Context, *webhook.Response) error {
			t.Error("OnEvent called")

			return nil
		},
		DedupContext: memoryRecord{webhook.NewMemoryDeduper(64)},
		Relay:        r,
		OnUnparsed: func(context.Context, *webhook.Unparsed) error {
			if calls.Add(1) == 1 {
				return errors.New("database down")
			}

			return nil
		},
	})
	require.NoError(t, err)
	body := strings.Replace(stmt("acc", "tx1", -1), `"amount":-1`, `"amount":-1.5`, 1)
	assert.Equal(t, http.StatusInternalServerError, serveBank(h, fromBank(t, body)))
	assert.Equal(t, http.StatusOK, serveBank(h, fromBank(t, body)))
	assert.Equal(t, http.StatusOK, serveBank(h, fromBank(t, body)), "a duplicate")
	assert.Equal(t, int32(2), calls.Load())
	eventually(t, func() bool { return r.Targets()[0].Delivered == 1 })
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, 1, rc.count())
	rc.mu.Lock()
	defer rc.mu.Unlock()
	assert.Equal(t, body, rc.bodies[0])
	assert.Equal(t, http.StatusOK, rc.codes[0], "a target without OnUnparsed answers 200 too")
}

// The bank is answered while the target still has the event. On the fake
// clock of a bubble the answer takes no time at all, unless something in the
// handler waits for the target.
func TestBanksAnswerDoesNotWaitForASlowTarget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const targetTakes = 10 * time.Second
		l := &attemptLog{answer: func(context.Context, int) outcome {
			time.Sleep(targetTakes)

			return ok200
		}}
		r := newRelay(t, Options{}, l)
		t.Cleanup(func() { shutdownNow(t, r) })
		var reported errs
		h := lockWaitHandler(t, r, time.Minute, reported.add)
		start := time.Now()
		assert.Equal(t, http.StatusOK, serveBank(h, fromBank(t, stmt("acc", "tx1", -1))))
		assert.Zero(t, time.Since(start), "the bank's answer waited")
		synctest.Wait()
		assert.Equal(t, 1, l.count())
		assert.Equal(t, TargetStatus{Host: "a.example", InFlight: 1}, counters(r.Targets()[0]))

		time.Sleep(targetTakes)
		synctest.Wait()
		assert.Equal(t, TargetStatus{Host: "a.example", Delivered: 1}, counters(r.Targets()[0]))
		assert.Empty(t, reported.text())
	})
}

func TestRedirectsAreNotFollowedNorRetried(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	var hits atomic.Int32
	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer redirecting.Close()
	h, r := relayHandler(t, nil, Target{URL: redirecting.URL})
	require.Equal(t, http.StatusOK, serveBank(h, fromBank(t, stmt("acc", "tx1", -1))))
	eventually(t, func() bool { return r.Targets()[0].Dropped == 1 })
	assert.Equal(t, int32(1), hits.Load())
	assert.Zero(t, elsewhere.Load())
}

func TestEnvironmentProxiesAreNotUsed(t *testing.T) {
	r, err := New(Options{})
	require.NoError(t, err)
	tr, ok := r.client.Transport.(*http.Transport)
	require.True(t, ok)
	assert.Nil(t, tr.Proxy)
	assert.True(t, tr.DisableCompression, "no Accept-Encoding of the relay's own")
}

// After Shutdown the handler answers 503, and no goroutine of the relay
// or of its connections is left.
func TestNothingOutlivesShutdown(t *testing.T) {
	rc := newReceiver(t)
	h, r := relayHandler(t, nil, Target{URL: rc.srv.URL})
	for _, id := range []string{"tx1", "tx2", "tx3"} {
		require.Equal(t, http.StatusOK, serveBank(h, fromBank(t, stmt("acc", id, -1))))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, r.Shutdown(ctx))
	assert.Equal(t, TargetStatus{Host: "127.0.0.1", Delivered: 3}, counters(r.Targets()[0]))
	assert.Equal(t, http.StatusServiceUnavailable, serveBank(h, fromBank(t, stmt("acc", "tx4", -1))))
	assert.Equal(t, 3, rc.count())

	eventually(t, func() bool {
		buf := make([]byte, 1<<20)
		stacks := string(buf[:runtime.Stack(buf, true)])
		return !strings.Contains(stacks, "webhook/relay.(*Relay)") &&
			!strings.Contains(stacks, "net/http.(*persistConn)")
	})
}
