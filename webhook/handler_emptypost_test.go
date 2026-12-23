package webhook

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// emptyPostProbe counts every function the handler can call for a
// delivery, so a test can say that none of them was called.
type emptyPostProbe struct {
	events, unparsed, unknown, other atomic.Int32
	keyFetches                       atomic.Int32
	claims                           spyClaims
	relay                            fakeRelay
	errs                             errLog
}

// spyClaims is a ClaimDeduper that counts its calls.
type spyClaims struct{ calls atomic.Int32 }

func (s *spyClaims) Claim(context.Context, string) (ClaimState, error) {
	s.calls.Add(1)

	return ClaimAcquired, nil
}

func (s *spyClaims) Complete(context.Context, string) error { s.calls.Add(1); return nil }

func (s *spyClaims) Release(context.Context, string) error { s.calls.Add(1); return nil }

// newEmptyPostHandler returns a handler with every optional part set, so
// that a delivery that reaches any of them is seen. The key is not loaded
// yet: a request that needs it is seen in keyFetches.
func newEmptyPostHandler(t *testing.T) (*Handler, *emptyPostProbe) {
	t.Helper()
	p := &emptyPostProbe{}
	h, err := NewHandler(context.Background(), Options{
		Keys: funcKeyProvider(func(context.Context) (*bank.ServerKey, error) {
			p.keyFetches.Add(1)

			return &bank.ServerKey{ID: "k1", PubKey: &otherPrivKey().PublicKey}, nil
		}),
		Accounts:       []string{"mine"},
		Relay:          &p.relay,
		DedupClaim:     &p.claims,
		OnError:        p.errs.add,
		OnEvent:        func(context.Context, *Response) error { p.events.Add(1); return nil },
		OnUnparsed:     func(context.Context, *Unparsed) error { p.unparsed.Add(1); return nil },
		OnUnknownType:  func(context.Context, []byte) { p.unknown.Add(1) },
		OnOtherAccount: func(context.Context, *Response) { p.other.Add(1) },
	})
	require.NoError(t, err)

	return h, p
}

// noHookCalled fails the test when a delivery reached the deduper, the
// relay or any of the caller's functions, or was reported as an error.
func (p *emptyPostProbe) noHookCalled(t *testing.T) {
	t.Helper()
	assert.Zero(t, p.events.Load(), "OnEvent")
	assert.Zero(t, p.unparsed.Load(), "OnUnparsed")
	assert.Zero(t, p.unknown.Load(), "OnUnknownType")
	assert.Zero(t, p.other.Load(), "OnOtherAccount")
	assert.Zero(t, p.claims.calls.Load(), "the deduper")
	assert.Empty(t, p.relay.forwarded(), "the relay")
	assert.Empty(t, p.errs.all(), "OnError")
}

func postWithBody(body string, header map[string]string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(body))
	for k, v := range header {
		r.Header.Set(k, v)
	}

	return r
}

// The bank checks a webhook address with a POST that has no body (the
// corporate spec's test request; the personal spec describes a GET, and
// monobank support (December 2026) says no test request is sent when the
// personal address is set). It is answered 200 whatever the headers say,
// and nothing is trusted or handed on: no key is fetched, no function of
// the caller runs.
func TestHandler_emptyPOSTIs200WithoutTouchingAnything(t *testing.T) {
	for _, tc := range []struct {
		name   string
		header map[string]string
	}{
		{"no headers", nil},
		{"bad signature", map[string]string{"X-Sign": "AAAA", "X-Key-Id": "k1"}},
		{"signature that is not base64", map[string]string{"X-Sign": "not base64!", "X-Key-Id": "k1"}},
		{"signature of another body", map[string]string{"X-Sign": testWebhookSign, "X-Key-Id": testServerKeyID}},
		{"unknown key id", map[string]string{"X-Sign": "AAAA", "X-Key-Id": "rotated"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, p := newEmptyPostHandler(t)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, postWithBody("", tc.header))

			assert.Equal(t, http.StatusOK, w.Code)
			assert.Empty(t, w.Body.String())
			assert.Zero(t, p.keyFetches.Load(), "the bank's key is not needed")
			p.noHookCalled(t)
		})
	}
}

// Only a body of zero length is the bank's check. A body that is one space
// or "{}" is not empty: it needs a signature first, as before.
func TestHandler_nonEmptyBodyStillNeedsASignature(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		header map[string]string
		errMsg string
	}{
		{"one space, unsigned", " ", nil, "missing X-Sign"},
		{"one space, bad signature", " ", map[string]string{"X-Sign": "AAAA", "X-Key-Id": "k1"}, "signature"},
		{"empty object, unsigned", "{}", nil, "missing X-Sign"},
		{"event, unsigned", testWebhookBody, nil, "missing X-Sign"},
		{"event, signature of another body", testWebhookBody + " ",
			map[string]string{"X-Sign": testWebhookSign, "X-Key-Id": testServerKeyID}, "signature"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, p := newEmptyPostHandler(t)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, postWithBody(tc.body, tc.header))

			assert.Equal(t, http.StatusUnauthorized, w.Code)
			require.Len(t, p.errs.all(), 1)
			assert.ErrorContains(t, p.errs.all()[0], tc.errMsg)
			assert.Zero(t, p.events.Load()+p.unparsed.Load()+p.unknown.Load()+p.other.Load(), "no function of the caller")
			assert.Zero(t, p.claims.calls.Load(), "the deduper")
			assert.Empty(t, p.relay.forwarded(), "the relay")
		})
	}
}

// A body of one space that is signed passes the signature check and goes to
// Parse like any other signed body: the empty-body answer is for zero bytes
// only.
func TestHandler_signedWhitespaceBodyIsNotTheBanksCheck(t *testing.T) {
	h, p := newEmptyPostHandler(t)
	r := postWithBody(" ", map[string]string{"X-Sign": signWith(t, otherPrivKey(), " "), "X-Key-Id": "k1"})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, int32(1), p.keyFetches.Load())
	assert.Equal(t, int32(1), p.unparsed.Load(), "a signed body Parse refuses goes to OnUnparsed")
	assert.Zero(t, p.events.Load())
}

// The other methods keep their answers, with or without a body.
func TestHandler_otherMethodsKeepTheirAnswers(t *testing.T) {
	for _, tc := range []struct {
		method string
		want   int
	}{
		{http.MethodGet, http.StatusOK},
		{http.MethodHead, http.StatusMethodNotAllowed},
		{http.MethodPut, http.StatusMethodNotAllowed},
		{http.MethodPatch, http.StatusMethodNotAllowed},
		{http.MethodDelete, http.StatusMethodNotAllowed},
		{http.MethodOptions, http.StatusMethodNotAllowed},
	} {
		t.Run(tc.method, func(t *testing.T) {
			h, p := newEmptyPostHandler(t)
			for _, body := range []string{"", testWebhookBody} {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest(tc.method, "/webhook", strings.NewReader(body)))
				assert.Equal(t, tc.want, w.Code)
			}
			assert.Zero(t, p.keyFetches.Load())
			p.noHookCalled(t)
		})
	}
}

// The shutdown check stays first: while the relay stops, even the bank's
// empty POST is answered 503, so the bank asks the next instance. A Handler
// built without NewHandler answers 503 as before.
func TestHandler_emptyPOSTKeepsTheEarlierChecks(t *testing.T) {
	t.Run("relay stopping", func(t *testing.T) {
		h, p := newEmptyPostHandler(t)
		p.relay.stopping.Store(true)
		assert.Equal(t, http.StatusServiceUnavailable, serve(h, postWithBody("", nil)))
		assert.Zero(t, p.keyFetches.Load())
		assert.Empty(t, p.relay.forwarded())
	})
	t.Run("not built with NewHandler", func(t *testing.T) {
		assert.Equal(t, http.StatusServiceUnavailable, serve(&Handler{}, postWithBody("", nil)))
	})
}

// Over a real server, where a request without a body and one sent with
// chunked encoding both arrive as a body that reads to EOF at once.
func TestHandler_emptyPOSTOverHTTP(t *testing.T) {
	h, p := newEmptyPostHandler(t)
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp, err := http.Post(srv.URL, "application/json", http.NoBody)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	// ContentLength -1 sends the empty body chunked.
	req, err := http.NewRequest(http.MethodPost, srv.URL, io.NopCloser(strings.NewReader("")))
	require.NoError(t, err)
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	assert.Zero(t, p.keyFetches.Load())
	p.noHookCalled(t)
}
