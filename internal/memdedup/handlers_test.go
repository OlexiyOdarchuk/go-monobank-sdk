package memdedup_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// tokens is a TokenDeduper of any package. It gives every claim a new token
// and records what comes back.
type tokens[S ~int] struct {
	mu    sync.Mutex
	state S // 0 means acquired
	fail  map[string]error
	calls []string
}

func (d *tokens[S]) call(name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, name)

	return d.fail[strings.Fields(name)[0]]
}

func (d *tokens[S]) Claim(context.Context, string) (S, string, error) {
	err := d.call("claim")
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state != 0 {
		return d.state, "", err
	}

	return 1, fmt.Sprint("token-", len(d.calls)), err
}

func (d *tokens[S]) Complete(_ context.Context, _, token string) error {
	return d.call("complete " + token)
}

func (d *tokens[S]) Release(_ context.Context, _, token string) error {
	return d.call("release " + token)
}

// options are the settings the packages have under the same names.
type options struct {
	token   any // *tokens of the package, or its MemoryDeduper
	memory  int // capacity of a MemoryDeduper in Dedup, 0 for none
	also    string
	onEvent func() error
	onError func(error)
	// onUnparsed is OnUnparsed where the package has one.
	onUnparsed func() error
}

type receiver struct {
	name string
	new  func(t *testing.T, o options) (http.Handler, error)
	body func(n int) string
	// deliver is a delivery of body; with forged its signature is another
	// key's.
	deliver   func(t *testing.T, body string, forged bool) *http.Request
	signature string // the header with the signature
	fake      func() (d any, calls func() []string, set func(state int, fail map[string]error))
	mem       func(capacity int) any
}

// request is delivery number n.
func (rc *receiver) request(t *testing.T, n int, forged bool) *http.Request {
	t.Helper()

	return rc.deliver(t, rc.body(n), forged)
}

func fakeOf[S ~int]() (any, func() []string, func(int, map[string]error)) {
	d := &tokens[S]{}

	return d, func() []string { return d.calls }, func(st int, fail map[string]error) { d.state, d.fail = S(st), fail }
}

type keyOnly struct{ key *bank.ServerKey }

func (k keyOnly) ServerKey(context.Context) (*bank.ServerKey, error) { return k.key, nil }

type merchantKey struct {
	s *monobanktest.AcquiringWebhookSigner
}

func (k merchantKey) PubKey(context.Context) (*acquiring.ServerKey, error) {
	return &acquiring.ServerKey{Key: k.s.PubKeyField()}, nil
}

func post(body string, header map[string]string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		r.Header.Set(k, v)
	}

	return r
}

func receivers(t *testing.T) []receiver {
	t.Helper()
	mine, err := secp256k1.GeneratePrivateKey()
	require.NoError(t, err)
	other, err := secp256k1.GeneratePrivateKey()
	require.NoError(t, err)
	provider := keyOnly{&bank.ServerKey{ID: "k", PubKey: mine.PubKey().ToECDSA()}}
	statement := func(n int) string {
		return fmt.Sprintf(`{"type":"StatementItem","data":{"account":"a","statementItem":`+
			`{"id":"id-%d","time":1789043696,"amount":-100,"operationAmount":-100,"currencyCode":980}}}`, n)
	}
	signed := func(_ *testing.T, body string, forged bool) *http.Request {
		key := mine
		if forged {
			key = other
		}
		digest := sha256.Sum256([]byte(body))
		// SignCompact puts one byte of its own before r and s.
		sign := ecdsa.SignCompact(key, digest[:], true)[1:]

		return post(body, map[string]string{"X-Sign": base64.StdEncoding.EncodeToString(sign), "X-Key-Id": "k"})
	}
	merchant, otherMerchant := monobanktest.NewAcquiringWebhookSigner(t), monobanktest.NewAcquiringWebhookSigner(t)
	company := monobanktest.NewBusinessWebhookSigner(t, "secret", "token")
	otherCompany := monobanktest.NewBusinessWebhookSigner(t, "another secret", "token")
	store, err := installment.New("store", "secret")
	require.NoError(t, err)
	otherStore, err := installment.New("store", "another secret")
	require.NoError(t, err)

	return []receiver{
		{
			name: "webhook", body: statement, deliver: signed, signature: "X-Sign", fake: fakeOf[webhook.ClaimState],
			mem: func(n int) any { return webhook.NewMemoryDeduper(n) },
			new: func(t *testing.T, o options) (http.Handler, error) {
				opts := webhook.Options{
					Keys: provider, OnError: o.onError, NoDedup: o.also == "NoDedup",
					OnEvent:    func(context.Context, *webhook.Response) error { return o.onEvent() },
					OnUnparsed: func(context.Context, *webhook.Unparsed) error { return o.onUnparsed() },
				}
				if o.token != nil {
					opts.DedupToken = o.token.(webhook.TokenDeduper)
				}
				if o.memory > 0 {
					opts.Dedup = webhook.NewMemoryDeduper(o.memory)
				}

				return webhook.NewHandler(t.Context(), opts)
			},
		},
		{
			name: "corporate", body: statement, deliver: signed, signature: "X-Sign", fake: fakeOf[webhook.ClaimState],
			mem: func(n int) any { return webhook.NewMemoryDeduper(n) },
			new: func(_ *testing.T, o options) (http.Handler, error) {
				opts := corporate.BankRequestOptions{
					Keys: provider, OnError: o.onError, NoDedup: o.also == "NoDedup",
					OnRequest: func(context.Context, []byte) error { return o.onEvent() },
				}
				if o.token != nil {
					opts.DedupToken = o.token.(webhook.TokenDeduper)
				}
				if o.memory > 0 {
					opts.Dedup = webhook.NewMemoryDeduper(o.memory)
				}

				return corporate.NewBankRequestHandler(opts)
			},
		},
		{
			name: "acquiring", fake: fakeOf[acquiring.ClaimState],
			mem: func(n int) any { return acquiring.NewMemoryDeduper(n) },
			body: func(n int) string {
				return fmt.Sprintf(`{"invoiceId":"i-%d","status":"success","amount":100,"ccy":980,`+
					`"modifiedDate":"2026-12-30T10:00:00Z"}`, n)
			},
			signature: "X-Sign",
			deliver: func(t *testing.T, body string, forged bool) *http.Request {
				s := merchant
				if forged {
					s = otherMerchant
				}

				return s.Request(t, http.MethodPost, "/", []byte(body))
			},
			new: func(t *testing.T, o options) (http.Handler, error) {
				opts := acquiring.WebhookHandlerOptions{
					Keys: merchantKey{merchant}, OnError: o.onError, NoDedup: o.also == "NoDedup",
					OnEvent:    func(context.Context, *acquiring.InvoiceStatusResponse) error { return o.onEvent() },
					OnUnparsed: func(context.Context, *acquiring.UnparsedWebhook) error { return o.onUnparsed() },
				}
				if o.token != nil {
					opts.DedupToken = o.token.(acquiring.TokenDeduper)
				}
				if o.memory > 0 {
					opts.Dedup = acquiring.NewMemoryDeduper(o.memory)
				}

				return acquiring.NewWebhookHandler(t.Context(), opts)
			},
		},
		{
			name: "business", fake: fakeOf[business.ClaimState],
			mem: func(n int) any { return business.NewMemoryDeduper(n) },
			body: func(n int) string {
				return fmt.Sprintf(`{"version":1,"payment":{"id":"p-%d","time":1789043696,"amount":1.00,`+
					`"currencyCode":"UAH","reverse":false,"status":"DONE"}}`, n)
			},
			signature: "X-Bank-Signature",
			deliver: func(t *testing.T, body string, forged bool) *http.Request {
				s := company
				if forged {
					s = otherCompany
				}

				return s.Request(t, "/", "payment.incoming", []byte(body))
			},
			new: func(_ *testing.T, o options) (http.Handler, error) {
				opts := business.WebhookHandlerOptions{
					SigningSecrets: []string{"secret"}, OnError: o.onError,
					Tokens:     func(context.Context) ([]string, error) { return []string{"token"}, nil },
					OnEvent:    func(context.Context, *business.WebhookEvent) error { return o.onEvent() },
					OnUnparsed: func(context.Context, *business.UnparsedWebhook) error { return o.onUnparsed() },
				}
				if o.token != nil {
					opts.DedupToken = o.token.(business.TokenDeduper)
				}
				if o.memory > 0 || o.also == "NoDedup" { // it has no NoDedup
					opts.Dedup = business.NewMemoryDeduper(o.memory)
				}

				return business.NewWebhookHandler(opts)
			},
		},
		{
			name: "installment", fake: fakeOf[installment.ClaimState],
			mem: func(n int) any { return installment.NewMemoryDeduper(n) },
			body: func(n int) string {
				return fmt.Sprintf(`{"order_id":"o-%d","state":"SUCCESS","order_sub_state":"ACTIVE"}`, n)
			},
			signature: installment.HeaderSignature,
			deliver: func(_ *testing.T, body string, forged bool) *http.Request {
				c := store
				if forged {
					c = otherStore
				}

				return post(body, map[string]string{installment.HeaderSignature: c.Sign([]byte(body))})
			},
			new: func(_ *testing.T, o options) (http.Handler, error) {
				opts := installment.CallbackHandlerOptions{
					Client: store, OnError: o.onError, NoDedup: o.also == "NoDedup",
					OnEvent: func(context.Context, *installment.OrderStateInfo) error { return o.onEvent() },
				}
				if o.token != nil {
					opts.DedupToken = o.token.(installment.TokenDeduper)
				}
				if o.memory > 0 {
					opts.Dedup = installment.NewMemoryDeduper(o.memory)
				}

				return installment.NewCallbackHandler(opts)
			},
		},
	}
}

// run is a handler under test with what its functions saw.
type run struct {
	h        http.Handler
	events   int
	unparsed int
	result   error
	errs     []error
}

func start(t *testing.T, rc *receiver, o options) *run {
	t.Helper()
	r := &run{}
	o.onEvent = func() error { r.events++; return r.result }
	o.onUnparsed = func() error { r.unparsed++; return nil }
	o.onError = func(err error) { r.errs = append(r.errs, err) }
	h, err := rc.new(t, o)
	require.NoError(t, err)
	r.h = h

	return r
}

func (r *run) send(req *http.Request) int {
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)

	return rec.Code
}

// The token of a claim comes back with its Complete or Release.
func TestHandlers_claimToken(t *testing.T) {
	for _, rc := range receivers(t) {
		t.Run(rc.name, func(t *testing.T) {
			d, calls, set := rc.fake()
			r := start(t, &rc, options{token: d})

			assert.Equal(t, http.StatusUnauthorized, r.send(rc.request(t, 1, true)))
			assert.Empty(t, calls(), "nothing is claimed before the signature is checked")
			assert.Len(t, r.errs, 1)

			assert.Equal(t, http.StatusOK, r.send(rc.request(t, 1, false)))
			r.result = errors.New("down")
			assert.Equal(t, http.StatusInternalServerError, r.send(rc.request(t, 2, false)))
			assert.Equal(t, []string{"claim", "complete token-1", "claim", "release token-3"}, calls())
			assert.Equal(t, 2, r.events)
			r.result, r.errs = nil, nil

			set(2, nil) // done
			assert.Equal(t, http.StatusOK, r.send(rc.request(t, 3, false)))
			assert.Empty(t, r.errs)
			set(3, nil) // busy
			assert.Equal(t, http.StatusServiceUnavailable, r.send(rc.request(t, 3, false)))
			set(42, nil)
			assert.Equal(t, http.StatusInternalServerError, r.send(rc.request(t, 3, false)))
			lost := errors.New("lost")
			set(0, map[string]error{"claim": lost})
			assert.Equal(t, http.StatusServiceUnavailable, r.send(rc.request(t, 3, false)))
			assert.Equal(t, 2, r.events)
			assert.Len(t, r.errs, 3)

			// The event is handled; only the record failed.
			set(0, map[string]error{"complete": lost})
			assert.Equal(t, http.StatusOK, r.send(rc.request(t, 3, false)))
			assert.Equal(t, http.StatusOK, r.send(rc.request(t, 3, false)))
			assert.Equal(t, 3, r.events)
			require.Len(t, r.errs, 4)
			assert.ErrorIs(t, r.errs[3], lost)
		})
	}
}

// Two handlers of one process that share a MemoryDeduper do not run the same
// event at once.
func TestHandlers_memoryDeduperClaims(t *testing.T) {
	for _, rc := range receivers(t) {
		t.Run(rc.name, func(t *testing.T) {
			d := rc.mem(0)
			second := start(t, &rc, options{token: d})
			during := 0
			o := options{token: d}
			o.onError = func(error) {}
			o.onEvent = func() error {
				during = second.send(rc.request(t, 1, false))

				return nil
			}
			h, err := rc.new(t, o)
			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, (&run{h: h}).send(rc.request(t, 1, false)))
			assert.Equal(t, http.StatusServiceUnavailable, during)
			assert.Equal(t, http.StatusOK, second.send(rc.request(t, 1, false)))
			assert.Zero(t, second.events)
		})
	}
}

func TestHandlers_tokenConflicts(t *testing.T) {
	for _, rc := range receivers(t) {
		for name, o := range map[string]options{"Dedup": {memory: 1}, "NoDedup": {also: "NoDedup"}} {
			o.token, _, _ = rc.fake()
			_, err := rc.new(t, o)
			require.Error(t, err, rc.name+" "+name)
			assert.Contains(t, err.Error(), "DedupToken")
		}
	}
}

// OnError hears once, and without a key, that the memory is too small.
func TestHandlers_reportAKeyForgottenTooEarly(t *testing.T) {
	for _, rc := range receivers(t) {
		for name, o := range map[string]options{"Dedup": {memory: 2}, "DedupToken": {token: rc.mem(2)}} {
			t.Run(rc.name+"/"+name, func(t *testing.T) {
				r := start(t, &rc, o)
				for n := range 2 {
					assert.Equal(t, http.StatusOK, r.send(rc.request(t, n, false)))
				}
				assert.Empty(t, r.errs)
				for n := range 3 {
					assert.Equal(t, http.StatusOK, r.send(rc.request(t, 2+n, false)))
				}
				require.Len(t, r.errs, 1)
				text := r.errs[0].Error()
				assert.True(t, strings.HasPrefix(text, rc.name+": "), text)
				assert.Contains(t, text, "NewMemoryDeduper")
				for _, value := range []string{"id-", "i-0", "p-0", "o-0", "|"} {
					assert.NotContains(t, text, value)
				}
			})
		}
	}
}

// The signature is checked before the body is parsed: a body that cannot be
// read says nothing about itself to a sender who did not sign it.
func TestHandlers_signatureIsCheckedBeforeTheBodyIsParsed(t *testing.T) {
	for _, rc := range receivers(t) {
		for _, body := range []string{`{`, `[]`, `{}`, `{"type":"StatementItem","data":{}}`} {
			for forgery, forge := range map[string]func() *http.Request{
				"missing": func() *http.Request {
					r := rc.deliver(t, body, false)
					r.Header.Del(rc.signature)

					return r
				},
				"wrong": func() *http.Request {
					r := rc.deliver(t, body, false)
					r.Header.Set(rc.signature, "AAAA")

					return r
				},
				"foreign": func() *http.Request { return rc.deliver(t, body, true) },
				"valid over another body": func() *http.Request {
					r := rc.deliver(t, body, false)
					r.Header.Set(rc.signature, rc.deliver(t, body+" ", false).Header.Get(rc.signature))

					return r
				},
			} {
				t.Run(rc.name+"/"+body+"/"+forgery, func(t *testing.T) {
					d, calls, _ := rc.fake()
					// A new handler has no recently fetched key, so a wrong
					// signature gets the final 401 and not a 503.
					r := start(t, &rc, options{token: d})
					assert.Equal(t, http.StatusUnauthorized, r.send(forge()))
					assert.Zero(t, r.events)
					assert.Zero(t, r.unparsed)
					assert.Empty(t, calls(), "the deduper was asked")
					assert.Len(t, r.errs, 1)
				})
			}

			// Signed, the same body gets past the check.
			d, _, _ := rc.fake()
			assert.NotEqual(t, http.StatusUnauthorized,
				start(t, &rc, options{token: d}).send(rc.deliver(t, body, false)), rc.name+" "+body)
		}
	}
}
