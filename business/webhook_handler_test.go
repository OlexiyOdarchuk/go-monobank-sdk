package business

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

const (
	whhSecret = "signing-secret"
	whhToken  = "access-token"
)

// whRun is a handler under test with everything it called.
type whRun struct {
	*WebhookHandler
	*webhookReceiver
	signer *monobanktest.BusinessWebhookSigner

	mu       sync.Mutex
	events   []*WebhookEvent
	unparsed []*UnparsedWebhook
	errs     []error
}

// newRun builds a handler whose functions record their calls; change edits
// the options first.
func newRun(t testing.TB, change func(*WebhookHandlerOptions)) *whRun {
	t.Helper()
	run := &whRun{signer: monobanktest.NewBusinessWebhookSigner(t, whhSecret, whhToken)}
	opts := WebhookHandlerOptions{
		SigningSecrets: []string{whhSecret},
		Tokens:         func(context.Context) ([]string, error) { return []string{whhToken}, nil },
		OnEvent: func(_ context.Context, e *WebhookEvent) error {
			run.mu.Lock()
			defer run.mu.Unlock()
			run.events = append(run.events, e)
			return nil
		},
		OnUnparsed: func(_ context.Context, u *UnparsedWebhook) error {
			run.mu.Lock()
			defer run.mu.Unlock()
			run.unparsed = append(run.unparsed, u)
			return nil
		},
		OnError: func(err error) {
			run.mu.Lock()
			defer run.mu.Unlock()
			run.errs = append(run.errs, err)
		},
	}
	if change != nil {
		change(&opts)
	}
	// As NewWebhookHandler does, keeping the receiver for the tests.
	rc, err := newWebhookReceiver(&opts)
	require.NoError(t, err)
	run.webhookReceiver = rc
	run.WebhookHandler = &WebhookHandler{receiver: func() *webhookReceiver { return rc }}
	return run
}

func (run *whRun) request(t testing.TB, body string) *http.Request {
	return run.signer.Request(t, "/webhook", "payment.incoming", []byte(body))
}

func (run *whRun) send(r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	run.ServeHTTP(rec, r)
	return rec
}

func (run *whRun) post(t testing.TB, body string) int { return run.send(run.request(t, body)).Code }

func (run *whRun) calls() int {
	run.mu.Lock()
	defer run.mu.Unlock()
	return len(run.events) + len(run.unparsed)
}

func (run *whRun) reported() []error {
	run.mu.Lock()
	defer run.mu.Unlock()
	return append([]error(nil), run.errs...)
}

// wantRefusal checks the status, that the body is {"error":"<text>"} and
// nothing else, that no function ran, and the single report to OnError.
func (run *whRun) wantRefusal(t *testing.T, rec *httptest.ResponseRecorder, status int, kind error) {
	t.Helper()
	require.Equal(t, status, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	var body map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Len(t, body, 1)
	assert.NotEmpty(t, body["error"])
	assert.Zero(t, run.calls(), "a function ran for a refused delivery")
	errs := run.reported()
	require.Len(t, errs, 1)
	if kind != nil {
		assert.ErrorIs(t, errs[0], kind)
	}
}

// whStatusBody is a payment that differs only in its status.
func whStatusBody(id, status string) string {
	return fmt.Sprintf(`{"payment":{"id":%q,"time":1789043696,"amount":1.00,"currencyCode":"UAH","reverse":false,"status":%q}}`,
		id, status)
}

func whRecv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

// The payment of the specification goes through the whole handler.
func TestWebhookHandler_SpecExample(t *testing.T) {
	run := newRun(t, nil)
	r := run.request(t, whSpecEvent)
	rec := run.send(r)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, run.reported())
	assert.Empty(t, run.unparsed)
	require.Len(t, run.events, 1)
	e := run.events[0]
	assert.Equal(t, WebhookPaymentIncoming, e.Type)
	assert.Equal(t, r.Header.Get("X-Bank-Event-Id"), e.EventID)
	assert.Equal(t, r.Header.Get("X-Bank-Delivery-Id"), e.DeliveryID)
	assert.Equal(t, r.Header.Get("X-Bank-Timestamp"), strconv.FormatInt(e.Timestamp.Unix(), 10))
	assert.Equal(t, "payment_123", e.Payment.ID)
	amount, err := e.Payment.AmountMoney()
	require.NoError(t, err)
	assert.Equal(t, int64(150000), amount.Minor)
}

func TestNewWebhookHandler_InvalidOptions(t *testing.T) {
	store, claims := newWhStore(), newWhClaims()
	tests := []struct {
		name   string
		change func(*WebhookHandlerOptions)
		text   string
	}{
		{"no secrets", func(o *WebhookHandlerOptions) { o.SigningSecrets = nil }, "SigningSecrets"},
		{"empty list", func(o *WebhookHandlerOptions) { o.SigningSecrets = []string{} }, "SigningSecrets"},
		{"empty secret", func(o *WebhookHandlerOptions) { o.SigningSecrets = []string{"PRIVATE", ""} }, "SigningSecrets"},
		{"not UTF-8", func(o *WebhookHandlerOptions) { o.SigningSecrets = []string{"PRIVATE\xff"} }, "SigningSecrets"},
		{"no Tokens", func(o *WebhookHandlerOptions) { o.Tokens = nil }, "Tokens"},
		{"no OnEvent", func(o *WebhookHandlerOptions) { o.OnEvent = nil }, "OnEvent"},
		{"no OnUnparsed", func(o *WebhookHandlerOptions) { o.OnUnparsed = nil }, "OnUnparsed"},
		{"Dedup, DedupContext", func(o *WebhookHandlerOptions) { o.Dedup, o.DedupContext = NewMemoryDeduper(1), store }, "Dedup"},
		{"Dedup, DedupClaim", func(o *WebhookHandlerOptions) { o.Dedup, o.DedupClaim = NewMemoryDeduper(1), claims }, "Dedup"},
		{"DedupContext, DedupClaim", func(o *WebhookHandlerOptions) { o.DedupContext, o.DedupClaim = store, claims }, "Dedup"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := WebhookHandlerOptions{
				SigningSecrets: []string{"PRIVATE"},
				Tokens:         func(context.Context) ([]string, error) { return nil, nil },
				OnEvent:        func(context.Context, *WebhookEvent) error { return nil },
				OnUnparsed:     func(context.Context, *UnparsedWebhook) error { return nil },
			}
			tt.change(&opts)
			h, err := NewWebhookHandler(opts)
			require.ErrorIs(t, err, ErrInvalidWebhookHandler)
			assert.Nil(t, h)
			assert.Contains(t, err.Error(), tt.text)
			assert.NotContains(t, err.Error(), "PRIVATE")
		})
	}
}

func TestWebhookHandler_MethodAndZeroValue(t *testing.T) {
	run := newRun(t, nil)
	for _, method := range []string{"GET", "HEAD", "PUT", "DELETE", "OPTIONS"} {
		r := run.request(t, whSpecEvent)
		r.Method = method
		rec := run.send(r)
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, method)
		assert.Equal(t, "POST", rec.Header().Get("Allow"))
	}
	assert.Zero(t, run.calls())
	assert.Empty(t, run.reported())

	for method, status := range map[string]int{"POST": 503, "GET": 405} {
		r := run.request(t, whSpecEvent)
		r.Method = method
		rec := httptest.NewRecorder()
		(&WebhookHandler{}).ServeHTTP(rec, r)
		assert.Equal(t, status, rec.Code, method)
	}
}

func TestWebhookHandler_EachHeader(t *testing.T) {
	const other = "11111111-2222-3333-4444-555555555555"
	tests := []struct {
		name    string
		kind    error // missing, empty, repeated or joined: 401
		altered string
		altKind error
		altCode int
	}{
		{"Authorization", ErrWebhookToken, "Bearer other", ErrWebhookToken, 401},
		{"X-Bank-Signature-Version", ErrWebhookHeader, "2", ErrWebhookVersion, 503},
		{"X-Bank-Event-Id", ErrWebhookHeader, other, ErrWebhookBadSignature, 401},
		{"X-Bank-Delivery-Id", ErrWebhookHeader, other, ErrWebhookBadSignature, 401},
		{"X-Bank-Event-Type", ErrWebhookHeader, "payment.outgoing", ErrWebhookBadSignature, 401},
		{"X-Bank-Timestamp", ErrWebhookHeader, "1", ErrWebhookBadSignature, 401},
		{"X-Bank-Signature", ErrWebhookHeader, strings.Repeat("0", 64), ErrWebhookBadSignature, 401},
	}
	for _, tt := range tests {
		for name, change := range map[string]func(http.Header){
			"missing":  func(h http.Header) { h.Del(tt.name) },
			"empty":    func(h http.Header) { h.Set(tt.name, "") },
			"repeated": func(h http.Header) { h.Add(tt.name, h.Get(tt.name)) },
			"joined":   func(h http.Header) { h.Set(tt.name, h.Get(tt.name)+", "+h.Get(tt.name)) },
		} {
			t.Run(tt.name+"/"+name, func(t *testing.T) {
				run := newRun(t, nil)
				r := run.request(t, whSpecEvent)
				change(r.Header)
				run.wantRefusal(t, run.send(r), 401, tt.kind)
			})
		}
		t.Run(tt.name+"/altered", func(t *testing.T) {
			run := newRun(t, nil)
			r := run.request(t, whSpecEvent)
			r.Header.Set(tt.name, tt.altered)
			run.wantRefusal(t, run.send(r), tt.altCode, tt.altKind)
		})
	}
}

// When several things are wrong, the earlier check gives the answer.
func TestWebhookHandler_CheckOrder(t *testing.T) {
	tooLarge := func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader(strings.Repeat(" ", 5000))) }
	set := func(name, value string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set(name, value) }
	}
	badToken, version2 := set("Authorization", "Bearer other"), set("X-Bank-Signature-Version", "2")
	badSignature := set("X-Bank-Signature", strings.Repeat("0", 64))
	noTokens := func(o *WebhookHandlerOptions) {
		o.Tokens = func(context.Context) ([]string, error) { return nil, nil }
	}
	tests := []struct {
		name    string
		options func(*WebhookHandlerOptions)
		changes []func(*http.Request)
		status  int
		kind    error
	}{
		{"no bearer, no tokens in force", noTokens, []func(*http.Request){set("Authorization", "Basic x")}, 401, ErrWebhookToken},
		{"no tokens in force, bad event id", noTokens, []func(*http.Request){set("X-Bank-Event-Id", "x")}, 401, ErrWebhookHeader},
		{"no tokens in force, no signature", noTokens, []func(*http.Request){func(r *http.Request) { r.Header.Del("X-Bank-Signature") }}, 401, ErrWebhookHeader},
		{"no tokens in force, malformed version", noTokens, []func(*http.Request){set("X-Bank-Signature-Version", "1 2")}, 401, ErrWebhookHeader},
		{"bad token, bad event id", nil, []func(*http.Request){badToken, set("X-Bank-Event-Id", "x")}, 401, ErrWebhookHeader},
		{"no tokens in force, version 2", noTokens, []func(*http.Request){version2}, 503, nil},
		{"bad token, version 2", nil, []func(*http.Request){badToken, version2}, 401, ErrWebhookToken},
		{"bad token, large body", nil, []func(*http.Request){badToken, tooLarge}, 401, ErrWebhookToken},
		{"version 2, bad event id", nil, []func(*http.Request){version2, set("X-Bank-Event-Id", "x")}, 503, ErrWebhookVersion},
		{"bad event id, large body", nil, []func(*http.Request){set("X-Bank-Event-Id", "x"), tooLarge}, 401, ErrWebhookHeader},
		{"large body, bad signature", nil, []func(*http.Request){tooLarge, badSignature}, 413, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := newRun(t, func(o *WebhookHandlerOptions) {
				o.MaxBodyBytes = 4096
				if tt.options != nil {
					tt.options(o)
				}
			})
			r := run.request(t, whSpecEvent)
			for _, change := range tt.changes {
				change(r)
			}
			run.wantRefusal(t, run.send(r), tt.status, tt.kind)
		})
	}

	// A body the SDK cannot read is not handed on before its signature.
	for _, body := range []string{"", "not JSON", `{"payment":{}}`} {
		run := newRun(t, nil)
		r := run.request(t, body)
		badSignature(r)
		run.wantRefusal(t, run.send(r), 401, ErrWebhookBadSignature)
	}
}

// The order of reading the body and checking its signature does not show in
// an answer, so this test reads the source.
func TestWebhookHandler_CheckOrderSource(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "webhook_handler.go", nil, 0)
	require.NoError(t, err)
	want := []string{
		"webhookBearer", "parseWebhookHeaders", "tokensInForce", "checkWebhookToken", "readWebhookBody",
		"checkWebhookSignature", "checkWebhookTime", "parseWebhookEvent",
	}
	var got []string
	ast.Inspect(file, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "accept" {
			return true
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := ""
			switch f := call.Fun.(type) {
			case *ast.Ident:
				name = f.Name
			case *ast.SelectorExpr:
				name = f.Sel.Name
			}
			for _, w := range want {
				if name == w {
					got = append(got, name)
				}
			}
			return true
		})
		return false
	})
	assert.Equal(t, want, got)
}

func TestWebhookHandler_TokensAndSecrets(t *testing.T) {
	for _, value := range []string{"Bearer " + whhToken, "bearer    " + whhToken, "BEARER  " + whhToken} {
		run := newRun(t, nil)
		r := run.request(t, whSpecEvent)
		r.Header.Set("Authorization", value)
		assert.Equal(t, 200, run.send(r).Code, value)
	}

	tokens := func(list []string, err error) func(*WebhookHandlerOptions) {
		return func(o *WebhookHandlerOptions) {
			o.Tokens = func(context.Context) ([]string, error) { return list, err }
		}
	}
	for _, list := range [][]string{{whhToken, "newer"}, {"older", whhToken}, {"", whhToken}} {
		assert.Equal(t, 200, newRun(t, tokens(list, nil)).post(t, whSpecEvent), "%q", list)
	}
	down := errors.New("token store is down")
	for _, tt := range []struct {
		list []string
		err  error
	}{{nil, nil}, {[]string{}, nil}, {[]string{"", ""}, nil}, {nil, down}, {[]string{whhToken}, down}} {
		run := newRun(t, tokens(tt.list, tt.err))
		run.wantRefusal(t, run.send(run.request(t, whSpecEvent)), 503, tt.err)
	}

	for _, secrets := range [][]string{{whhSecret, "new"}, {"old", whhSecret}} {
		run := newRun(t, func(o *WebhookHandlerOptions) { o.SigningSecrets = secrets })
		// The handler has its own copy of the list.
		secrets[0], secrets[1] = "x", "y"
		assert.Equal(t, 200, run.post(t, whSpecEvent))
	}

	for _, name := range []string{
		"Authorization", "X-Bank-Signature-Version", "X-Bank-Event-Id", "X-Bank-Delivery-Id",
		"X-Bank-Event-Type", "X-Bank-Timestamp", "X-Bank-Signature",
	} {
		called := false
		run := newRun(t, func(o *WebhookHandlerOptions) {
			o.Tokens = func(context.Context) ([]string, error) { called = true; return []string{whhToken}, nil }
		})
		r := run.request(t, whSpecEvent)
		r.Header.Set(name, "?")
		run.wantRefusal(t, run.send(r), 401, nil)
		assert.False(t, called, "Tokens was asked about a request with a malformed "+name)
	}
}

type whContextKey struct{}

func TestWebhookHandler_TokensContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newRun(t, func(o *WebhookHandlerOptions) {
			o.Tokens = func(ctx context.Context) ([]string, error) {
				assert.Equal(t, "value", ctx.Value(whContextKey{}))
				<-ctx.Done()
				return nil, ctx.Err()
			}
		})
		start := time.Now()
		r := run.request(t, whSpecEvent)
		r = r.WithContext(context.WithValue(t.Context(), whContextKey{}, "value"))
		run.wantRefusal(t, run.send(r), 503, context.DeadlineExceeded)
		assert.Equal(t, 3*time.Second, time.Since(start))
	})
}

func TestWebhookHandler_Window(t *testing.T) {
	for _, tt := range []struct {
		sentAt time.Duration // relative to the server's clock
		text   string        // reported to OnError; empty means accepted
	}{
		{0, ""}, {-300 * time.Second, ""}, {300 * time.Second, ""},
		{-301 * time.Second, "301 s behind"}, {301 * time.Second, "301 s ahead"},
	} {
		t.Run(tt.sentAt.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				run := newRun(t, nil)
				send := func(change func(http.Header)) *httptest.ResponseRecorder {
					r := run.signer.RequestAt(t, time.Now().Add(tt.sentAt), "/", "payment.incoming", []byte(whSpecEvent))
					change(r.Header)
					return run.send(r)
				}
				rec := send(func(http.Header) {})
				if tt.text == "" {
					assert.Equal(t, 200, rec.Code)
					return
				}
				run.wantRefusal(t, rec, 503, ErrWebhookStale)
				assert.Contains(t, run.errs[0].Error(), tt.text)
				assert.NotContains(t, rec.Body.String(), "301")

				// With a wrong signature it is 401, not 503.
				run.errs = nil
				run.wantRefusal(t, send(func(h http.Header) { h.Set("X-Bank-Signature", strings.Repeat("0", 64)) }),
					401, ErrWebhookBadSignature)
			})
		})
	}
}

func TestWebhookHandler_ContentTypeIsOnlyReported(t *testing.T) {
	for name, values := range map[string][]string{
		"missing": nil, "text": {"text/plain"}, "repeated": {"application/json", "application/json"},
	} {
		t.Run(name, func(t *testing.T) {
			run := newRun(t, nil)
			r := run.request(t, whSpecEvent)
			r.Header["Content-Type"] = values
			assert.Equal(t, 200, run.send(r).Code)
			assert.Len(t, run.events, 1)
			require.Len(t, run.errs, 1)
			assert.Contains(t, run.errs[0].Error(), "Content-Type")
		})
	}
}

type whBrokenBody struct {
	data io.Reader
	err  error
}

func (b whBrokenBody) Read(p []byte) (int, error) {
	if n, err := b.data.Read(p); err == nil {
		return n, nil
	}
	return 0, b.err
}

func TestWebhookHandler_Body(t *testing.T) {
	t.Run("limit", func(t *testing.T) {
		limit := func(n int) func(*WebhookHandlerOptions) {
			return func(o *WebhookHandlerOptions) { o.MaxBodyBytes = int64(n) }
		}
		assert.Equal(t, 200, newRun(t, limit(len(whSpecEvent))).post(t, whSpecEvent))
		run := newRun(t, limit(len(whSpecEvent)-1))
		run.wantRefusal(t, run.send(run.request(t, whSpecEvent)), 413, nil)
		_, ok := errors.AsType[*http.MaxBytesError](run.errs[0])
		assert.True(t, ok, "%v", run.errs[0])
	})
	t.Run("default limit", func(t *testing.T) {
		for _, n := range []int64{0, -1} {
			run := newRun(t, func(o *WebhookHandlerOptions) { o.MaxBodyBytes = n })
			body := whSpecEvent + strings.Repeat(" ", DefaultWebhookMaxBodyBytes-len(whSpecEvent))
			assert.Equal(t, 200, run.post(t, body))
			assert.Equal(t, 413, run.post(t, body+" "))
		}
	})
	t.Run("broken off", func(t *testing.T) {
		cause := fmt.Errorf("PRIVATE: %w", io.ErrUnexpectedEOF)
		run := newRun(t, nil)
		r := run.request(t, whSpecEvent)
		r.Body = io.NopCloser(whBrokenBody{strings.NewReader(whSpecEvent[:20]), cause})
		run.wantRefusal(t, run.send(r), 408, io.ErrUnexpectedEOF)
		assert.NotContains(t, run.errs[0].Error(), "PRIVATE", "net/http can quote the request in such an error")
	})
	t.Run("malformed trailer", func(t *testing.T) {
		raw, err := http.ReadRequest(bufio.NewReader(strings.NewReader(
			"POST / HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\nPRIVATE\r\n\r\n")))
		require.NoError(t, err)
		run := newRun(t, nil)
		r := run.request(t, "{}")
		r.Body = raw.Body
		run.wantRefusal(t, run.send(r), 408, nil)
		reported := run.errs[0]
		cause, ok := errors.AsType[textproto.ProtocolError](reported)
		require.True(t, ok)
		require.Contains(t, cause.Error(), "PRIVATE", "the cause does not quote the trailer any more")
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d", "%q", "%x"} {
			printed := fmt.Sprintf(verb, reported)
			assert.NotContains(t, printed, "PRIVATE", verb)
			assert.NotContains(t, printed, "50524956415445", verb) // in hex
		}
		assert.NotContains(t, whLogged(reported), "PRIVATE")
	})
}

// An event the SDK cannot read goes to OnUnparsed, once; its bytes stay as
// they were whatever happens to the request's buffer.
func TestWebhookHandler_Unparsed(t *testing.T) {
	const body = `{"payment":{"id":"pay"}}`
	run := newRun(t, nil)
	buffer := []byte(body)
	r := run.request(t, body)
	r.Body = io.NopCloser(bytes.NewReader(buffer))
	require.Equal(t, 200, run.send(r).Code)
	for i := range buffer {
		buffer[i] = 'x'
	}
	assert.Equal(t, 200, run.post(t, whSpecEvent))
	require.Len(t, run.unparsed, 1)
	assert.Equal(t, body, string(run.unparsed[0].Body))
	assert.Equal(t, "payment.time: missing", run.unparsed[0].Reason)
	assert.Empty(t, run.reported())

	assert.Equal(t, 200, run.post(t, body))
	assert.Len(t, run.unparsed, 1, "a repeat")
	assert.Equal(t, 200, run.post(t, ""))
	assert.Len(t, run.unparsed, 2, "a signed empty body")

	r = run.signer.Request(t, "/", "payment.refunded", []byte(whSpecEvent))
	assert.Equal(t, 200, run.send(r).Code)
	assert.Len(t, run.unparsed, 3, "an unknown event type")
	assert.Len(t, run.events, 1)

	fail := errors.New("storage is down")
	failing := newRun(t, func(o *WebhookHandlerOptions) {
		o.OnUnparsed = func(context.Context, *UnparsedWebhook) error { return fail }
	})
	for range 2 {
		assert.Equal(t, 500, failing.post(t, body))
	}
	require.Len(t, failing.errs, 2)
	assert.ErrorIs(t, failing.errs[1], fail)
}

// whStore is a ContextDeduper whose calls can fail.
type whStore struct {
	mu             sync.Mutex
	keys           map[string]bool
	hasErr, addErr error
	limits         []time.Duration // the time Add had left
}

func newWhStore() *whStore { return &whStore{keys: map[string]bool{}} }

func (s *whStore) Has(_ context.Context, key string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keys[key], s.hasErr
}

func (s *whStore) Add(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	deadline, _ := ctx.Deadline()
	s.limits = append(s.limits, time.Until(deadline))
	if err := errors.Join(ctx.Err(), s.addErr); err != nil {
		return err
	}
	s.keys[key] = true
	return nil
}

// whClaims is a ClaimDeduper that several handlers can share.
type whClaims struct {
	mu                         sync.Mutex
	state                      map[string]ClaimState
	answer                     ClaimState // when set, what Claim returns
	claimErr, doneErr, freeErr error
	completed, released        int
	limits                     []time.Duration // the time Complete and Release had left
}

func newWhClaims() *whClaims { return &whClaims{state: map[string]ClaimState{}} }

func (s *whClaims) Claim(_ context.Context, key string) (ClaimState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claimErr != nil || s.answer != 0 {
		return s.answer, s.claimErr
	}
	if st, ok := s.state[key]; ok {
		return st, nil
	}
	s.state[key] = ClaimBusy
	return ClaimAcquired, nil
}

func (s *whClaims) left(ctx context.Context) error {
	deadline, _ := ctx.Deadline()
	s.limits = append(s.limits, time.Until(deadline))
	return ctx.Err()
}

func (s *whClaims) Complete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.completed++
	if err := errors.Join(s.left(ctx), s.doneErr); err != nil {
		return err
	}
	s.state[key] = ClaimDone
	return nil
}

func (s *whClaims) Release(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.released++
	if err := errors.Join(s.left(ctx), s.freeErr); err != nil {
		return err
	}
	delete(s.state, key)
	return nil
}

// whDedupers sets each kind of deduper; "default" sets none.
func whDedupers() map[string]func(*WebhookHandlerOptions) {
	return map[string]func(*WebhookHandlerOptions){
		"default":      func(*WebhookHandlerOptions) {},
		"Dedup":        func(o *WebhookHandlerOptions) { o.Dedup = NewMemoryDeduper(0) },
		"DedupContext": func(o *WebhookHandlerOptions) { o.DedupContext = newWhStore() },
		"DedupClaim":   func(o *WebhookHandlerOptions) { o.DedupClaim = newWhClaims() },
	}
}

func TestWebhookHandler_Dedup(t *testing.T) {
	for name, set := range whDedupers() {
		t.Run(name, func(t *testing.T) {
			// The first run fails, the second panics.
			fail := errors.New("queue is down")
			var runs atomic.Int32
			run := newRun(t, func(o *WebhookHandlerOptions) {
				set(o)
				o.OnEvent = func(context.Context, *WebhookEvent) error {
					switch runs.Add(1) {
					case 1:
						return fail
					case 2:
						panic("boom")
					}
					return nil
				}
			})
			assert.Equal(t, 500, run.post(t, whStatusBody("p", "PENDING")))
			require.Len(t, run.errs, 1)
			assert.ErrorIs(t, run.errs[0], fail)
			assert.PanicsWithValue(t, "boom", func() { run.post(t, whStatusBody("p", "PENDING")) })
			assert.Zero(t, run.inflight.Len())
			assert.Equal(t, 200, run.post(t, whStatusBody("p", "PENDING")), "the key was released")
			assert.Equal(t, int32(3), runs.Load())
			assert.Equal(t, 200, run.post(t, whStatusBody("p", "PENDING")), "a repeat")
			assert.Equal(t, int32(3), runs.Load())
			assert.Equal(t, 200, run.post(t, whStatusBody("p", "DONE")), "another event of the payment")
			assert.Equal(t, int32(4), runs.Load())
			assert.Len(t, run.errs, 2, "the error and the panic")
			assert.Zero(t, run.inflight.Len())
		})
	}
}

func TestWebhookHandler_FailingStore(t *testing.T) {
	down := errors.New("store is down")
	const busy, done, other = ClaimBusy, ClaimDone, ClaimState(42)
	tests := []struct {
		name          string
		store         ContextDeduper
		claims        *whClaims
		onEvent       error
		first, second int
		runs          int32
		reports       int
	}{
		{"Has fails", &whStore{hasErr: down}, nil, nil, 503, 503, 0, 2},
		{"Add fails", &whStore{addErr: down}, nil, nil, 200, 200, 1, 1},
		{"Claim fails", nil, &whClaims{claimErr: down}, nil, 503, 503, 0, 2},
		{"unknown state", nil, &whClaims{answer: other}, nil, 500, 500, 0, 2},
		{"busy", nil, &whClaims{answer: busy}, nil, 503, 503, 0, 2},
		{"done", nil, &whClaims{answer: done}, nil, 200, 200, 0, 0},
		{"Complete fails", nil, &whClaims{state: map[string]ClaimState{}, doneErr: down}, nil, 200, 200, 1, 1},
		{"Release fails", nil, &whClaims{state: map[string]ClaimState{}, freeErr: down}, down, 500, 503, 1, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var runs atomic.Int32
			run := newRun(t, func(o *WebhookHandlerOptions) {
				o.DedupContext = tt.store
				if tt.claims != nil {
					o.DedupClaim = tt.claims
				}
				o.OnEvent = func(context.Context, *WebhookEvent) error { runs.Add(1); return tt.onEvent }
			})
			assert.Equal(t, tt.first, run.post(t, whSpecEvent))
			assert.Equal(t, tt.second, run.post(t, whSpecEvent))
			assert.Equal(t, tt.runs, runs.Load())
			assert.Len(t, run.errs, tt.reports, "%v", run.errs)
			for _, err := range run.errs {
				assert.NotContains(t, err.Error(), "payment_123")
			}
		})
	}
}

// A store that cannot answer now is a temporary failure: 503, with the body
// and headers the 500 had, so the bank delivers the event again. A state that
// no ClaimState names is a mistake of the deduper and stays 500.
func TestWebhookHandler_StoreFailureAnswer(t *testing.T) {
	down := errors.New("store is down")
	const text = `{"error":"the event could not be checked for a repeat"}` + "\n"
	tests := []struct {
		name   string
		set    func(*WebhookHandlerOptions)
		status int
		cause  error
	}{
		{"Has fails", func(o *WebhookHandlerOptions) { o.DedupContext = &whStore{hasErr: down} }, 503, down},
		{"Claim fails", func(o *WebhookHandlerOptions) { o.DedupClaim = &whClaims{claimErr: down} }, 503, down},
		{"unknown state", func(o *WebhookHandlerOptions) { o.DedupClaim = &whClaims{answer: ClaimState(42)} }, 500, nil},
	}
	for _, tt := range tests {
		// The event is read, or it is a signed body the SDK cannot read:
		// both go through the same check.
		for body, kind := range map[string]string{whSpecEvent: "event", `{"payment":{"id":"pay"}}`: "unparsed"} {
			t.Run(tt.name+"/"+kind, func(t *testing.T) {
				run := newRun(t, tt.set)
				rec := run.send(run.request(t, body))
				assert.Equal(t, tt.status, rec.Code)
				assert.Equal(t, text, rec.Body.String())
				assert.Equal(t, http.Header{"Content-Type": {"application/json"}}, rec.Header())
				assert.Zero(t, run.calls(), "a function ran")
				errs := run.reported()
				require.Len(t, errs, 1)
				if tt.cause != nil {
					assert.ErrorIs(t, errs[0], tt.cause)
				}
				assert.Contains(t, errs[0].Error(), "business: webhook dedup check")
			})
		}
	}
}

// Keys that could not be recorded are remembered, the last 1024 of them.
func TestWebhookHandler_UnrecordedIsBounded(t *testing.T) {
	run := newRun(t, func(o *WebhookHandlerOptions) { o.DedupContext = &whStore{addErr: errors.New("down")} })
	for i := range 1025 {
		require.Equal(t, 200, run.post(t, whStatusBody(strconv.Itoa(i), "DONE")))
	}
	run.post(t, whStatusBody("1024", "DONE"))
	assert.Len(t, run.events, 1025)
	run.post(t, whStatusBody("0", "DONE"))
	assert.Len(t, run.events, 1026, "the oldest key was forgotten")
}

// The bank hangs up after 15 s; the event is still finished and recorded.
func TestWebhookHandler_EventContext(t *testing.T) {
	for _, tt := range []struct{ option, want time.Duration }{
		{0, 30 * time.Second}, {-1, 30 * time.Second}, {40 * time.Second, 40 * time.Second},
	} {
		synctest.Test(t, func(t *testing.T) {
			claims := newWhClaims()
			var result error
			run := newRun(t, func(o *WebhookHandlerOptions) {
				o.EventTimeout = tt.option
				o.DedupClaim = claims
				o.OnEvent = func(ctx context.Context, _ *WebhookEvent) error {
					assert.Equal(t, "value", ctx.Value(whContextKey{}))
					start := time.Now()
					<-ctx.Done()
					assert.Equal(t, tt.want, time.Since(start))
					return result
				}
			})
			for _, result = range []error{errors.New("too slow"), nil} {
				ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), whContextKey{}, "value"), 15*time.Second)
				run.send(run.request(t, whSpecEvent).WithContext(ctx))
				cancel()
			}
			assert.Equal(t, 1, claims.released)
			assert.Equal(t, 1, claims.completed)
			// Each had its own 2 s although EventTimeout was used up.
			assert.Equal(t, []time.Duration{2 * time.Second, 2 * time.Second}, claims.limits)
			assert.Equal(t, 200, run.post(t, whSpecEvent), "the repeat finds it recorded")
			assert.Equal(t, 1, claims.completed)
		})
	}
}

// whCheckHook runs in Has and Claim with their context.
type whCheckHook struct {
	*whStore
	*whClaims
	check func(ctx context.Context) error
}

func (s whCheckHook) Has(ctx context.Context, key string) (bool, error) {
	if err := s.check(ctx); err != nil {
		return false, err
	}
	return s.whStore.Has(ctx, key)
}

func (s whCheckHook) Claim(ctx context.Context, key string) (ClaimState, error) {
	if err := s.check(ctx); err != nil {
		return 0, err
	}
	return s.whClaims.Claim(ctx, key)
}

// The deduper's check has 2 s of its own, whatever EventTimeout is. The
// request ending meanwhile does not stop it.
func TestWebhookHandler_CheckContext(t *testing.T) {
	for name, set := range map[string]func(*WebhookHandlerOptions, whCheckHook){
		"Has":   func(o *WebhookHandlerOptions, s whCheckHook) { o.DedupContext = s },
		"Claim": func(o *WebhookHandlerOptions, s whCheckHook) { o.DedupClaim = s },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.WithValue(t.Context(), whContextKey{}, "value"))
				defer cancel()
				run := newRun(t, func(o *WebhookHandlerOptions) {
					o.EventTimeout = 40 * time.Second
					set(o, whCheckHook{newWhStore(), newWhClaims(), func(store context.Context) error {
						deadline, ok := store.Deadline()
						assert.True(t, ok)
						assert.Equal(t, 2*time.Second, time.Until(deadline))
						assert.Equal(t, "value", store.Value(whContextKey{}))
						cancel()
						synctest.Wait()
						return store.Err()
					}})
				})
				assert.Equal(t, 200, run.send(run.request(t, whSpecEvent).WithContext(ctx)).Code)
				assert.Len(t, run.events, 1)
				assert.Empty(t, run.errs)
			})
		})
	}
}

// An OnError that panics does not lose the key of an event that was
// processed but not recorded. Its claim stays held in the store: other
// replicas do not get it.
func TestWebhookHandler_OnErrorPanicKeepsTheKey(t *testing.T) {
	down := errors.New("store is down")
	for name, set := range map[string]func(*WebhookHandlerOptions){
		"Add": func(o *WebhookHandlerOptions) { o.DedupContext = &whStore{addErr: down} },
		"Complete": func(o *WebhookHandlerOptions) {
			o.DedupClaim = &whClaims{state: map[string]ClaimState{}, doneErr: down}
		},
	} {
		t.Run(name, func(t *testing.T) {
			var claims *whClaims
			run := newRun(t, func(o *WebhookHandlerOptions) {
				set(o)
				claims, _ = o.DedupClaim.(*whClaims)
				o.OnError = func(err error) { panic(err) }
			})
			assert.Equal(t, 200, run.post(t, whSpecEvent), "the panic does not change the answer")
			assert.Equal(t, 200, run.post(t, whSpecEvent))
			assert.Len(t, run.events, 1)
			if claims != nil {
				assert.Zero(t, claims.released, "the claim was released")
				assert.Len(t, claims.state, 1)
				for _, st := range claims.state {
					assert.Equal(t, ClaimBusy, st)
				}
			}
		})
	}
}

func TestWebhookHandler_ManyIdenticalDeliveries(t *testing.T) {
	for name, set := range whDedupers() {
		t.Run(name, func(t *testing.T) {
			run := newRun(t, set)
			var wg sync.WaitGroup
			codes := make([]int, 100)
			for i := range codes {
				r := run.request(t, whSpecEvent)
				wg.Go(func() { codes[i] = run.send(r).Code })
			}
			wg.Wait()
			for _, code := range codes {
				assert.Equal(t, 200, code)
			}
			assert.Len(t, run.events, 1)
			assert.Zero(t, run.inflight.Len())
		})
	}
}

// PENDING and DONE of one payment run one after the other; another payment
// does not wait. A delivery whose request ends while it waits gets 503.
func TestWebhookHandler_OnePaymentAtATime(t *testing.T) {
	entered, release := make(chan string, 4), make(chan struct{})
	var running, most atomic.Int32
	run := newRun(t, func(o *WebhookHandlerOptions) {
		o.OnEvent = func(_ context.Context, e *WebhookEvent) error {
			if e.Payment.ID == "other" {
				return nil
			}
			most.Store(max(most.Load(), running.Add(1)))
			defer running.Add(-1)
			entered <- string(e.Payment.Status)
			<-release
			return nil
		}
	})
	waiting := make(chan string, 4)
	run.inflight.OnWait = func(key string) { waiting <- key }
	start := func(r *http.Request) <-chan int {
		code := make(chan int, 1)
		go func() { code <- run.send(r).Code }()
		return code
	}

	pending := start(run.request(t, whStatusBody("p", "PENDING")))
	assert.Equal(t, "PENDING", whRecv(t, entered, "PENDING to run"))
	done := start(run.request(t, whStatusBody("p", "DONE")))
	assert.Equal(t, "p", whRecv(t, waiting, "DONE to wait"))
	assert.Equal(t, 200, run.post(t, whStatusBody("other", "DONE")))

	ctx, cancel := context.WithCancel(t.Context())
	gone := start(run.request(t, whStatusBody("p", "DECLINED")).WithContext(ctx))
	whRecv(t, waiting, "DECLINED to wait")
	cancel()
	assert.Equal(t, 503, whRecv(t, gone, "the answer to the ended request"))
	require.Len(t, run.reported(), 1)
	assert.ErrorIs(t, run.reported()[0], context.Canceled)

	close(release)
	assert.Equal(t, 200, whRecv(t, pending, "the answer to PENDING"))
	assert.Equal(t, 200, whRecv(t, done, "the answer to DONE"))
	assert.Equal(t, int32(1), most.Load())
	assert.Zero(t, run.inflight.Len())
}

// Two instances that share a ClaimDeduper do not both process an event.
func TestWebhookHandler_TwoInstances(t *testing.T) {
	claims := newWhClaims()
	entered, release := make(chan struct{}), make(chan struct{})
	a := newRun(t, func(o *WebhookHandlerOptions) {
		o.DedupClaim = claims
		o.OnEvent = func(context.Context, *WebhookEvent) error { close(entered); <-release; return nil }
	})
	b := newRun(t, func(o *WebhookHandlerOptions) { o.DedupClaim = claims })
	first, r := make(chan int, 1), a.request(t, whSpecEvent)
	go func() { first <- a.send(r).Code }()
	whRecv(t, entered, "the first instance")
	assert.Equal(t, 503, b.post(t, whSpecEvent))
	close(release)
	assert.Equal(t, 200, whRecv(t, first, "the first answer"))
	assert.Equal(t, 200, b.post(t, whSpecEvent))
	assert.Zero(t, b.calls())
}

// Over a real server a panic breaks the connection, so the bank repeats.
func TestWebhookHandler_PanicBreaksTheConnection(t *testing.T) {
	run := newRun(t, func(o *WebhookHandlerOptions) {
		o.OnEvent = func(context.Context, *WebhookEvent) error { panic(http.ErrAbortHandler) }
	})
	srv := httptest.NewServer(run)
	defer srv.Close()
	resp, err := srv.Client().Do(run.signer.Request(t, srv.URL, "payment.incoming", []byte(whSpecEvent)))
	if err == nil {
		_ = resp.Body.Close()
	}
	assert.Error(t, err)
}

func TestWebhookHandler_HoldsNothingPrivate(t *testing.T) {
	const marker = "PRIVATE"
	private := func(o *WebhookHandlerOptions) {
		o.SigningSecrets = []string{marker + "-secret"}
		o.Tokens = func(context.Context) ([]string, error) { return []string{marker + "-token"}, nil }
	}
	run := newRun(t, private)
	run.signer = monobanktest.NewBusinessWebhookSigner(t, marker+"-secret", marker+"-token")
	clean := func(what, s string) {
		t.Helper()
		assert.NotContains(t, s, marker, what)
		assert.NotContains(t, s, fmt.Sprintf("%x", marker), what)
	}

	opts := WebhookHandlerOptions{Dedup: NewMemoryDeduper(0), OnError: func(error) {}, BodyTimeout: 3 * time.Second}
	private(&opts)
	opts.Dedup.Add(marker)
	shown := whLogged(opts) + whLogged(&opts)
	clean("options", shown)
	assert.Contains(t, shown, "signingSecrets:***")
	assert.Contains(t, shown, "tokensSet:true")
	assert.Contains(t, fmt.Sprintf("%v", opts), "bodyTimeout:3s")

	payment := `{"payment":{"id":"PRIVATE","externalReference":"PRIVATE","time":1789043696,"description":"PRIVATE",` +
		`"amount":1.00,"currencyCode":"PRIVATE","receiptId":"PRIVATE","salaryRegistryId":"PRIVATE",` +
		`"counterEdrpou":"PRIVATE","counterIban":"PRIVATE","companyIban":"PRIVATE","counterName":"PRIVATE",` +
		`"reverse":false,"status":"PRIVATE","ultimateDebit":{"name":"PRIVATE","idCode":"PRIVATE"}}}`
	unreadable := strings.Replace(payment, `"reverse":false`, `"reverse":"PRIVATE","PRIVATE":1`, 1)

	requests := map[string]*http.Request{
		"payment":    run.request(t, payment),
		"unreadable": run.request(t, unreadable),
		"not JSON":   run.request(t, marker),
		"type":       run.signer.Request(t, "/PRIVATE", "payment.PRIVATE", []byte(payment)),
		"stale":      run.signer.RequestAt(t, time.Now().Add(-time.Hour), "/", "payment.incoming", []byte(payment)),
	}
	for name := range whHeader() {
		for i, value := range []string{marker, "Bearer " + marker, "payment." + marker + ".x"} {
			r := run.request(t, payment)
			r.Header.Set(name, value)
			requests[fmt.Sprint(name, i)] = r
		}
	}
	for name, r := range requests {
		rec := run.send(r)
		clean(name+": the answer", rec.Body.String()+fmt.Sprint(rec.Header()))
	}
	// The same with functions and a store that fail.
	failing := newRun(t, func(o *WebhookHandlerOptions) {
		private(o)
		o.DedupClaim = &whClaims{claimErr: errors.New("down")}
	})
	failing.signer = run.signer
	clean("a failing store", failing.send(failing.request(t, payment)).Body.String())

	errs := append(run.reported(), failing.reported()...)
	assert.Greater(t, len(errs), 20)
	for _, err := range errs {
		clean("OnError", fmt.Sprintf("%v %+v %s %q %x", err, err, err, err, err))
	}
	require.Len(t, run.unparsed, 3)
	for _, u := range run.unparsed {
		clean("report", u.IssueURL()+u.Report()+u.Message())
	}

	// A handler keeps no secret in what fmt prints, nested or not.
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d", "%q", "%x"} {
		clean("handler", fmt.Sprintf(verb, run.WebhookHandler)+fmt.Sprintf(verb, struct{ h *WebhookHandler }{run.WebhookHandler}))
	}
}

// whIndependentMAC is the signature rule read from the specification again.
func whIndependentMAC(secret, ts, eventID, deliveryID, eventType, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = io.WriteString(mac, strings.Join([]string{ts, eventID, deliveryID, eventType, body}, "."))
	return hex.EncodeToString(mac.Sum(nil))
}

func FuzzWebhookRequest(f *testing.F) {
	f.Add("Bearer "+whhToken, "1", whEventID, whDeliveryID, whType, whTime, whSigNew, whSecretNew, whBody, int16(0), false)
	f.Add("bearer  "+whhToken, "1", whEventID, whDeliveryID, whType, "", "", "s", whSpecEvent, int16(0), true)
	f.Add("Bearer "+whhToken, "1", whEventID, whDeliveryID, whType, "", "", "s", whPayment, int16(301), true)
	f.Add("Bearer "+whhToken, "1", whEventID, whDeliveryID, "payment.new", "", "", "s", "", int16(-5), true)
	f.Add("Bearer "+whhToken, "2", "", "", "", "", "", "\xff", "{", int16(0), true)
	f.Add("Bearer other", "1", whEventID, whDeliveryID, whType, "1", "", "", strings.Repeat(" ", 3000), int16(0), false)
	f.Fuzz(func(t *testing.T, auth, version, eventID, deliveryID, eventType, ts, sig, secret, body string, skew int16, sign bool) {
		calls := 0
		h, err := NewWebhookHandler(WebhookHandlerOptions{
			SigningSecrets: []string{secret},
			Tokens:         func(context.Context) ([]string, error) { return []string{whhToken}, nil },
			OnEvent:        func(context.Context, *WebhookEvent) error { calls++; return nil },
			OnUnparsed:     func(context.Context, *UnparsedWebhook) error { calls++; return nil },
			MaxBodyBytes:   2048,
		})
		if valid := secret != "" && utf8.ValidString(secret); (err == nil) != valid {
			t.Fatalf("secret %q: error %v", secret, err)
		}
		if err != nil {
			return
		}
		if sign {
			ts = strconv.FormatInt(time.Now().Unix()+int64(skew), 10)
			sig = whIndependentMAC(secret, ts, eventID, deliveryID, eventType, body)
		}
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		for name, value := range map[string]string{
			"Authorization": auth, "X-Bank-Signature-Version": version, "X-Bank-Event-Id": eventID,
			"X-Bank-Delivery-Id": deliveryID, "X-Bank-Event-Type": eventType, "X-Bank-Timestamp": ts, "X-Bank-Signature": sig,
		} {
			r.Header.Set(name, value)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)

		genuine := sig == whIndependentMAC(secret, ts, eventID, deliveryID, eventType, body)
		switch rec.Code {
		case 200:
			if !genuine || !strings.HasSuffix(auth, " "+whhToken) || version != "1" || calls != 1 {
				t.Fatalf("accepted: genuine %v, Authorization %q, version %q, %d calls", genuine, auth, version, calls)
			}
			sent, err := strconv.ParseInt(ts, 10, 64)
			// The clock may have moved on by a few seconds since the check.
			if age := time.Now().Unix() - sent; err != nil || age > 310 || age < -300 {
				t.Fatalf("accepted a timestamp %q, %d s old", ts, age)
			}
		case 401, 413, 503:
			if calls != 0 {
				t.Fatalf("%d after %d calls", rec.Code, calls)
			}
		default:
			t.Fatalf("status %d", rec.Code)
		}
		wellFormed := auth == "Bearer "+whhToken && version == "1" && whUUIDShape.MatchString(eventID) &&
			whUUIDShape.MatchString(deliveryID) && whTypeShape.MatchString(eventType)
		// A few seconds are left for the clock to move on.
		if sign && wellFormed && len(body) <= 2048 && -290 < skew && skew < 290 && rec.Code != 200 {
			t.Fatalf("a genuine delivery got %d: %s", rec.Code, rec.Body)
		}
	})
}
