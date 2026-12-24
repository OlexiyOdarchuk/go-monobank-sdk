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
	"time"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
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
	assert.True(t, strings.HasPrefix(got.Get("User-Agent"), "monobank-relay/"), got.Get("User-Agent"))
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

func TestBanksAnswerDoesNotWaitForASlowTarget(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	defer close(release)
	h, r := relayHandler(t, nil, Target{URL: slow.URL})
	start := time.Now()
	assert.Equal(t, http.StatusOK, serveBank(h, fromBank(t, stmt("acc", "tx1", -1))))
	assert.Less(t, time.Since(start), time.Second)
	eventually(t, func() bool { return r.Targets()[0].InFlight == 1 })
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
