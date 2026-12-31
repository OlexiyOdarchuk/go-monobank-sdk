package acquiring

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// hookServer serves a WebhookHandler on a real connection.
type hookServer struct {
	t      *testing.T
	h      *WebhookHandler
	srv    *httptest.Server
	signer *monobanktest.AcquiringWebhookSigner

	mu   sync.Mutex
	errs []error
	seen []*InvoiceStatusResponse
}

func newHookServer(t *testing.T, opts WebhookHandlerOptions) *hookServer {
	t.Helper()
	s := &hookServer{t: t, signer: monobanktest.NewAcquiringWebhookSigner(t)}
	opts.Keys = funcPubKeyProvider(func(context.Context) (*ServerKey, error) { return keyOf(s.signer), nil })
	opts.OnError = func(err error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.errs = append(s.errs, err)
	}
	if opts.OnEvent == nil {
		opts.OnEvent = func(_ context.Context, inv *InvoiceStatusResponse) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.seen = append(s.seen, inv)

			return nil
		}
	}
	h, err := NewWebhookHandler(context.Background(), opts)
	require.NoError(t, err)
	s.h, s.srv = h, httptest.NewServer(h)
	t.Cleanup(s.srv.Close)

	return s
}

// send posts body with sign as it is, or without X-Sign when it is "".
func (s *hookServer) send(ctx context.Context, body, sign string) (int, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, s.srv.URL, strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	if sign != "" {
		r.Header.Set("X-Sign", sign)
	}
	res, err := s.srv.Client().Do(r)
	if err != nil {
		return 0, err
	}

	return res.StatusCode, res.Body.Close()
}

func signatureOf(t *testing.T, signer *monobanktest.AcquiringWebhookSigner, body string) string {
	t.Helper()

	return signer.Request(t, http.MethodPost, "/", []byte(body)).Header.Get("X-Sign")
}

func (s *hookServer) post(body string) int {
	s.t.Helper()
	code, err := s.send(context.Background(), body, signatureOf(s.t, s.signer, body))
	require.NoError(s.t, err)

	return code
}

// The spec (v2412) requires invoiceId, status, amount and ccy of an invoice
// state. A signed body without them, or one of another shape, must not reach
// OnEvent with empty fields.
func TestWebhookHandler_unparsed(t *testing.T) {
	for body, reason := range map[string]string{
		`{}`:   "invoiceId: missing",
		`null`: "invoiceId: missing",
		`{"status":"success","amount":4200,"ccy":980}`:                                 "invoiceId: missing",
		`{"invoiceId":"","status":"success","amount":4200,"ccy":980}`:                  "invoiceId: missing",
		`{"invoiceId":"  ","status":"success","amount":4200,"ccy":980}`:                "invoiceId: missing",
		`{"invoiceId":"p2_x","amount":4200,"ccy":980}`:                                 "status: missing",
		`{"invoiceId":"p2_x","status":null,"amount":4200,"ccy":980}`:                   "status: missing",
		`{"invoiceId":"p2_x","status":"success","ccy":980}`:                            "amount: missing",
		`{"invoiceId":"p2_x","status":"success","amount":null,"ccy":980}`:              "amount: missing",
		`{"invoiceId":"p2_x","status":"success","amount":4200}`:                        "ccy: missing",
		`{"invoiceId":"p2_x","status":"success","amount":4200,"ccy":null}`:             "ccy: missing",
		`{"invoiceId":"p2_x","status":"success","amount":"4200","ccy":980}`:            "amount: expected an integer, got a string",
		`{"invoiceId":7,"status":"success","amount":4200,"ccy":980}`:                   "invoiceId: expected a string, got a number",
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":1,"cancelList":{}}`:   "cancelList: expected an array, got an object",
		`{"subscriptionId":"s2_AbrCdXyZ13","status":"active","amount":4200,"ccy":980}`: "invoiceId: missing",
		// The spec requires the status of a refund too.
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980,"cancelList":[null]}`:                                "cancelList[].status: missing",
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980,"cancelList":[{}]}`:                                  "cancelList[].status: missing",
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980,"cancelList":[{"amount":1,"ccy":980}]}`:              "cancelList[].status: missing",
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980,"cancelList":[{"status":null}]}`:                     "cancelList[].status: missing",
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980,"cancelList":[{"status":"success"},{"status":" "}]}`: "cancelList[].status: missing",
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980,"cancelList":[{"status":7}]}`:                        "cancelList[].status: expected a string, got a number",
		// A key that comes twice, also in another letter case.
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980,"invoiceId":""}`: "invoiceId: repeated",
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980,"INVOICEID":""}`: "invoiceId: repeated",
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980,"amount":null}`:  "amount: repeated",
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980,"CCY":null}`:     "ccy: repeated",
		`[]`:    "body: expected an object, got an array",
		`{oops`: "the body is not JSON",
		``:      "the body is not JSON",
	} {
		t.Run(body, func(t *testing.T) {
			s := newHookServer(t, WebhookHandlerOptions{})
			assert.Equal(t, http.StatusBadRequest, s.post(body), "without OnUnparsed the event is refused")
			assert.Empty(t, s.seen)
			require.Len(t, s.errs, 1)
			require.ErrorIs(t, s.errs[0], ErrWebhookUnparsed)
			assert.Contains(t, s.errs[0].Error(), reason)

			var got []*UnparsedWebhook
			fail := errors.New("store down")
			s = newHookServer(t, WebhookHandlerOptions{OnUnparsed: func(_ context.Context, u *UnparsedWebhook) error {
				got = append(got, u)

				return fail
			}})
			assert.Equal(t, http.StatusInternalServerError, s.post(body))
			fail = nil
			assert.Equal(t, http.StatusOK, s.post(body))
			assert.Equal(t, http.StatusOK, s.post(body), "a repeat is answered from the deduper")
			require.Len(t, got, 2)
			assert.Equal(t, body, string(got[1].Body))
			assert.Equal(t, reason, got[1].Reason)
			assert.Equal(t, reason, UnparsedWebhook{Body: []byte(body)}.reason())
			assert.Empty(t, s.seen)
		})
	}
}

// Zero is a value, and an unusual modifiedDate or an unknown status does not
// make an event unreadable.
func TestWebhookHandler_readable(t *testing.T) {
	s := newHookServer(t, WebhookHandlerOptions{})
	for _, body := range []string{
		`{"invoiceId":"p2_x","status":"created","amount":0,"ccy":980}`,
		`{"invoiceId":"p2_x","status":"somethingNew","amount":1,"ccy":980}`,
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980,"modifiedDate":"yesterday"}`,
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980,"cancelList":null}`,
		`{"invoiceId":"p2_x","status":"success","amount":1,"ccy":980,"cancelList":[{"status":"processing"},{"status":"somethingNew"}]}`,
	} {
		assert.Equal(t, http.StatusOK, s.post(body), body)
	}
	assert.Len(t, s.seen, 5)
	assert.Empty(t, s.errs)
}

func TestUnparsedWebhook_showsNoValue(t *testing.T) {
	u := UnparsedWebhook{
		Body:   []byte(`{"invoiceId":"p2_SECRET","amount":"SECRET","SECRETkey":{"maskedPan":"SECRET"}}`),
		Reason: "amount: expected an integer, got a string",
	}
	assert.Contains(t, u.Report(), `"invoiceId"`)
	assert.Contains(t, u.Report(), `"maskedPan"`)
	for _, text := range []string{
		u.Message(), u.Report(), u.IssueURL(), fmt.Sprintf("%v %+v %#v %s %d", u, u, u, u, u), fmt.Sprintf("%#v", &u), u.LogValue().String(),
	} {
		assert.NotContains(t, text, "SECRET")
	}
	assert.Contains(t, u.IssueURL(), "webhook%3Aacquiring")
	long := UnparsedWebhook{Body: []byte(`{` + strings.Repeat(`"k":1,`, 5000) + `"amount":"x"}`), Reason: strings.Repeat("r", 9000)}
	assert.LessOrEqual(t, len(long.IssueURL()), 6<<10)
}

func invoiceState(id, status string) string {
	return `{"invoiceId":"` + id + `","status":"` + status + `","amount":4200,"ccy":980}`
}

// slowInvoice is a server whose OnEvent holds the states of invoice "a"
// until release gets a value.
func slowInvoice(t *testing.T, noDedup bool) (s *hookServer, entered chan string, release, waiting chan struct{}) {
	t.Helper()
	entered, release, waiting = make(chan string, 4), make(chan struct{}), make(chan struct{}, 4)
	s = newHookServer(t, WebhookHandlerOptions{
		NoDedup: noDedup,
		OnEvent: func(_ context.Context, inv *InvoiceStatusResponse) error {
			entered <- inv.InvoiceID + " " + string(inv.Status)
			if inv.InvoiceID == "a" {
				<-release
			}

			return nil
		},
	})
	s.h.inflight.OnWait = func(string) { waiting <- struct{}{} }

	return s, entered, release, waiting
}

// async is send in a goroutine; -1 means no answer.
func (s *hookServer) async(ctx context.Context, body string) <-chan int {
	sign, done := signatureOf(s.t, s.signer, body), make(chan int, 1)
	go func() {
		code, err := s.send(ctx, body, sign)
		if err != nil {
			code = -1
		}
		done <- code
	}()

	return done
}

// The docs tell a shop to compare modifiedDate, a read and a write that two
// states of one invoice must not do at once.
func TestWebhookHandler_statesOfOneInvoiceTakeTurns(t *testing.T) {
	for name, noDedup := range map[string]bool{"deduper": false, "NoDedup": true} {
		t.Run(name, func(t *testing.T) {
			s, entered, release, waiting := slowInvoice(t, noDedup)
			first := s.async(context.Background(), invoiceState("a", "processing"))
			assert.Equal(t, "a processing", recv(t, entered))
			second := s.async(context.Background(), invoiceState("a", "success"))
			recv(t, waiting)

			// Another invoice does not wait.
			assert.Equal(t, http.StatusOK, s.post(invoiceState("b", "success")))
			assert.Equal(t, "b success", recv(t, entered))

			// A waiting delivery leaves the queue with its request.
			ctx, cancel := context.WithCancel(context.Background())
			gone := s.async(ctx, invoiceState("a", "hold"))
			recv(t, waiting)
			cancel()
			assert.Equal(t, -1, recv(t, gone))
			require.Eventually(t, func() bool {
				s.mu.Lock()
				defer s.mu.Unlock()

				return len(s.errs) == 1 && errors.Is(s.errs[0], context.Canceled)
			}, 5*time.Second, time.Millisecond)
			assert.Empty(t, entered, "nothing of invoice a ran meanwhile")

			release <- struct{}{}
			assert.Equal(t, http.StatusOK, recv(t, first))
			assert.Equal(t, "a success", recv(t, entered))
			release <- struct{}{}
			assert.Equal(t, http.StatusOK, recv(t, second))
			assert.Empty(t, entered)
			require.Eventually(t, func() bool { return s.h.inflight.Len() == 0 }, 5*time.Second, time.Millisecond)
		})
	}
}

// countClaims is a deduper that counts every call.
type countClaims struct{ calls int }

func (c *countClaims) Claim(context.Context, string) (ClaimState, error) {
	c.calls++

	return ClaimAcquired, nil
}
func (c *countClaims) Complete(context.Context, string) error { c.calls++; return nil }
func (c *countClaims) Release(context.Context, string) error  { c.calls++; return nil }

// forgeries are the values of X-Sign that do not verify over body.
func forgeries(t *testing.T, signer *monobanktest.AcquiringWebhookSigner, body string) map[string]string {
	t.Helper()
	good := []byte(signatureOf(t, signer, body))
	good[len(good)/2] ^= 1 // still base64: the letters are paired by this bit

	return map[string]string{
		"missing":                 "",
		"wrong":                   string(good),
		"of another key":          signatureOf(t, monobanktest.NewAcquiringWebhookSigner(t), body),
		"valid over another body": signatureOf(t, signer, body+" "),
	}
}

// Every path starts after the signature: a delivery that does not verify is
// refused whatever its body, and nothing but OnError hears of it.
func TestWebhookHandler_nothingBeforeTheSignature(t *testing.T) {
	for name, body := range map[string]string{
		"state":      invoiceState("p2_x", "success"),
		"no id":      `{"status":"success","amount":4200,"ccy":980}`,
		"no amount":  `{"invoiceId":"p2_x","status":"success","ccy":980}`,
		"not JSON":   `{oops`,
		"empty body": ``,
		"stale":      `{"invoiceId":"p2_x","status":"success","amount":4200,"ccy":980,"modifiedDate":"2000-01-01T00:00:00Z"}`,
	} {
		for _, forgery := range []string{"missing", "wrong", "of another key", "valid over another body"} {
			t.Run(name+"/"+forgery, func(t *testing.T) {
				claims := &countClaims{}
				s := newHookServer(t, WebhookHandlerOptions{
					DedupClaim: claims, MaxAge: time.Hour,
					OnUnparsed: func(context.Context, *UnparsedWebhook) error { t.Error("OnUnparsed called"); return nil },
				})
				locked := 0
				s.h.inflight.OnLock = func(string) { locked++ }
				code, err := s.send(context.Background(), body, forgeries(t, s.signer, body)[forgery])
				require.NoError(t, err)
				assert.Equal(t, http.StatusUnauthorized, code)
				assert.Empty(t, s.seen)
				assert.Zero(t, claims.calls, "the deduper was asked")
				assert.Zero(t, locked, "the delivery took a place in the queue")
				require.Len(t, s.errs, 1)
				for _, not := range []error{ErrWebhookUnparsed, ErrWebhookStale, ErrWebhookNoTimestamp} {
					assert.NotErrorIs(t, s.errs[0], not)
				}
			})
		}
	}
}

// A delivery that does not verify is answered while a state of the invoice
// it names is being handled: it does not wait for it.
func TestWebhookHandler_forgedStateDoesNotQueue(t *testing.T) {
	s, entered, release, waiting := slowInvoice(t, false)
	first := s.async(context.Background(), invoiceState("a", "processing"))
	recv(t, entered)
	body := invoiceState("a", "success")
	for name, sign := range forgeries(t, s.signer, body) {
		code, err := s.send(context.Background(), body, sign)
		require.NoError(t, err)
		// 503 while the key was fetched too recently to be fetched again.
		assert.Contains(t, []int{http.StatusUnauthorized, http.StatusServiceUnavailable}, code, name)
	}
	assert.Empty(t, waiting)
	assert.Equal(t, 1, s.h.inflight.Len())
	release <- struct{}{}
	assert.Equal(t, http.StatusOK, recv(t, first))
	assert.Empty(t, entered)
}
