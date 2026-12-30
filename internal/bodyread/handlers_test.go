package bodyread_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
)

// A personal event the bank signed with its key, the vector of the webhook
// package's tests, and the installment spec's callback signed with the
// sandbox secret.
const (
	personalBody         = `{"type":"StatementItem","data":{"account":"GdIXP9tJybhRwW4yl457iw","statementItem":{"id":"XfHmJ0KH0p1jVAw58w","time":1778612175,"description":"Поповнення «Донатики🥰»","mcc":4829,"originalMcc":4829,"amount":-20000,"operationAmount":-20000,"currencyCode":980,"commissionRate":0,"cashbackAmount":0,"balance":62360,"hold":true,"receiptId":"ACAB-X504-7TP3-143T"}}}`
	personalSign         = "hqiXbiDWs4lCkg/i9cZaqWBHgvio2PhGNnzkBiU7MBJxnODkMf8RYKsaLke8gbm+1XSvZgmMHPYFw3XswwL7Qw=="
	personalPubKey       = "BNDZP+AGoRC+ER1plDSUCHOw2/aBNIocmD2gS/v34/b0iQ1HBo+oS3/f402e3OXA5uCxakSjuxGMP6X0XP9VIUk="
	personalKeyID        = "2626ff34473bb66260b930af946fa9641a06bcd4"
	installmentSecret    = "secret_98765432--123-123"
	installmentBody      = `{"order_id":"fa4a8249-336e-4e6d-9b85-79bc8be62377","state":"IN_PROCESS","order_sub_state":"WAITING_FOR_STORE_CONFIRM"}`
	installmentSignature = "CE1ALTdJn2dCaK6XWvxgcsOwVx8l5eB9n9gwnpwV4Bs="
)

// endpoint is a handler with a request it processes with the status want.
type endpoint struct {
	name    string
	handler http.Handler
	method  string
	path    string
	header  http.Header
	body    string
	want    int
	reports *atomic.Int32
	last    *atomic.Pointer[error] // of OnError
}

// endpoints are every handler of the SDK that reads a request body.
func endpoints(t *testing.T, limit time.Duration) []endpoint {
	t.Helper()
	const adminSecret = "admin-secret-of-forty-characters-0123456"
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	fake := monobanktest.NewServer(t).
		WithServerKey(map[string]any{
			"serverKeyId": personalKeyID, "serverPubKey": personalPubKey, "serverTimeMsec": int64(1778612175000),
		}).
		WithAcquiringPubKey(signer)
	var out []endpoint
	add := func(name string, req *http.Request, body string, want int, build func(onError func(error)) (http.Handler, error)) {
		reports, last := new(atomic.Int32), new(atomic.Pointer[error])
		h, err := build(func(err error) { last.Store(&err); reports.Add(1) })
		require.NoError(t, err)
		out = append(out, endpoint{name, h, req.Method, req.URL.Path, req.Header, body, want, reports, last})
	}
	post := func(path string, header ...string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, path, http.NoBody)
		for i := 0; i < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}

		return req
	}
	signed := post("/", "X-Sign", personalSign, "X-Key-Id", personalKeyID)

	add("webhook", signed, personalBody, 200, func(onError func(error)) (http.Handler, error) {
		return webhook.NewHandler(t.Context(), webhook.Options{
			Keys: bank.New(fake.Option()), BodyTimeout: limit, OnError: onError,
			OnEvent: func(context.Context, *webhook.Response) error { return nil },
		})
	})
	add("corporate", signed, personalBody, 200, func(onError func(error)) (http.Handler, error) {
		return corporate.NewBankRequestHandler(corporate.BankRequestOptions{
			Keys: bank.New(fake.Option()), BodyTimeout: limit, OnError: onError,
			OnRequest: func(context.Context, []byte) error { return nil },
		})
	})
	callback := `{"requestId":"sig-1"}`
	add("corporate signature callback", post("/"), callback, 200, func(onError func(error)) (http.Handler, error) {
		return corporate.NewSignatureCallbackHandler(corporate.SignatureCallbackOptions{
			BodyTimeout: limit, OnError: onError,
			OnRequestID: func(context.Context, string) error { return nil },
		})
	})
	invoice := `{"invoiceId":"p2_9ZgpZVsl3","status":"success","amount":4200,"ccy":980,"modifiedDate":"2026-12-16T10:01:00Z"}`
	add("acquiring", signer.Request(t, http.MethodPost, "/", []byte(invoice)), invoice, 200,
		func(onError func(error)) (http.Handler, error) {
			return acquiring.NewWebhookHandler(t.Context(), acquiring.WebhookHandlerOptions{
				Keys: acquiring.New("token", fake.Option()), BodyTimeout: limit, OnError: onError,
				OnEvent: func(context.Context, *acquiring.InvoiceStatusResponse) error { return nil },
			})
		})
	add("installment", post("/", installment.HeaderSignature, installmentSignature), installmentBody, 200,
		func(onError func(error)) (http.Handler, error) {
			store, err := installment.New("test_store_with_confirm", installmentSecret, installment.WithBaseURL(fake.URL()))
			require.NoError(t, err)

			return installment.NewCallbackHandler(installment.CallbackHandlerOptions{
				Client: store, BodyTimeout: limit, OnError: onError,
				OnEvent: func(context.Context, *installment.OrderStateInfo) error { return nil },
			})
		})
	payment := `{}` // signed, though not a payment: it goes to OnUnparsed
	add("business payment", monobanktest.NewBusinessWebhookSigner(t, "signing-secret", "access-token").
		Request(t, "/", "payment.incoming", []byte(payment)), payment, 200,
		func(onError func(error)) (http.Handler, error) {
			return business.NewWebhookHandler(business.WebhookHandlerOptions{
				SigningSecrets: []string{"signing-secret"}, BodyTimeout: limit, OnError: onError,
				Tokens:     func(context.Context) ([]string, error) { return []string{"access-token"}, nil },
				OnEvent:    func(context.Context, *business.WebhookEvent) error { return nil },
				OnUnparsed: func(context.Context, *business.UnparsedWebhook) error { return nil },
			})
		})
	tokenSecret := strings.Repeat("s", 40)
	tokenRequest := monobanktest.BusinessTokenRequest(t, "/", "login", tokenSecret)
	credentials, err := io.ReadAll(tokenRequest.Body)
	require.NoError(t, err)
	add("business token", tokenRequest, string(credentials), 200, func(onError func(error)) (http.Handler, error) {
		return business.NewTokenHandler(business.TokenHandlerOptions{
			Credentials: []business.TokenCredentials{{Login: "login", TokenSecret: tokenSecret}},
			BodyTimeout: limit, OnError: onError,
		})
	})

	for _, e := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPost, "/personal/webhook", `{"webHookUrl":""}`, 200},
		// The URL and the target are refused only after the body is read.
		{http.MethodPost, "/relay/v1/targets", `{"url":""}`, 400},
		{http.MethodPatch, "/relay/v1/targets/aaaaaaaaaaaaaaaa", `{"paused":true}`, 404},
		{http.MethodPost, "/relay/v1/keys", `{"name":"desk"}`, 200},
		{http.MethodPatch, "/relay/v1/keys/KEY", `{"name":"desk"}`, 200},
	} {
		req := post(e.path, "X-Token", adminSecret)
		req.Method = e.method
		add("relay "+e.method+" "+e.path, req, e.body, e.want, func(onError func(error)) (http.Handler, error) {
			r, err := relay.New(relay.Options{AnyAccount: true, OnError: onError, API: &relay.APIOptions{
				IngressURL: "https://relay.example/mono/hook", BodyTimeout: limit, AdminSecret: relay.NewSecret(adminSecret),
			}})
			if err != nil {
				return nil, err
			}
			key, err := r.IssueKey(t.Context(), relay.KeyRequest{Name: "desk"})
			req.URL.Path = strings.Replace(req.URL.Path, "KEY", key.Info.ID, 1)

			return r.APIHandler(), err
		})
	}

	return out
}

func serve(t *testing.T, h http.Handler, h2 bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.EnableHTTP2 = h2
	srv.StartTLS()
	t.Cleanup(srv.Close)

	return srv
}

// answer is a response with its body read.
type answer struct {
	status int
	body   string
	close  bool // the server closes the connection
	reused bool // the connection was one used before
}

// send sends body, of unknown length.
func (e *endpoint) send(t *testing.T, srv *httptest.Server, h2 bool, body io.Reader) (got answer) {
	t.Helper()
	// Shorter than the default limit: a handler that ignores its own fails.
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	// Do waits for a read of the body in progress, also when ctx has ended.
	if c, ok := body.(io.Closer); ok {
		defer context.AfterFunc(ctx, func() { _ = c.Close() })()
	}
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { got.reused = info.Reused },
	})
	req, err := http.NewRequestWithContext(ctx, e.method, srv.URL+e.path, body)
	require.NoError(t, err)
	req.Header = e.header.Clone()
	req.ContentLength = -1
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	text, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, h2, resp.ProtoMajor == 2)
	got.status, got.body, got.close = resp.StatusCode, string(text), resp.Close

	return got
}

func eachEndpoint(t *testing.T, limit time.Duration, test func(t *testing.T, e *endpoint, srv *httptest.Server, h2 bool)) {
	t.Helper()
	for _, h2 := range []bool{false, true} {
		for _, e := range endpoints(t, limit) {
			t.Run(fmt.Sprintf("%s h2=%v", e.name, h2), func(t *testing.T) {
				t.Parallel()
				test(t, &e, serve(t, e.handler, h2), h2)
			})
		}
	}
}

func TestEveryHandlerAnswers408ToAStalledBody(t *testing.T) {
	eachEndpoint(t, 150*time.Millisecond, func(t *testing.T, e *endpoint, srv *httptest.Server, h2 bool) {
		reader, writer := io.Pipe()
		defer writer.Close()
		go func() { _, _ = io.WriteString(writer, e.body[:1]) }()
		got := e.send(t, srv, h2, reader)
		assert.Equal(t, http.StatusRequestTimeout, got.status)
		assert.Equal(t, !h2, got.close, "Connection: close")
		if strings.HasPrefix(e.name, "relay ") {
			assert.JSONEq(t, `{"errCode":"BAD_REQUEST","errText":"the body did not arrive whole"}`, got.body)
		}
		assert.EqualValues(t, 1, e.reports.Load(), "OnError")
	})
}

func TestEveryHandlerProcessesASlowBodyWithinTheLimit(t *testing.T) {
	eachEndpoint(t, 5*time.Second, func(t *testing.T, e *endpoint, srv *httptest.Server, h2 bool) {
		reader, writer := io.Pipe()
		go func() {
			half := len(e.body) / 2
			for _, part := range []string{e.body[:1], e.body[1:half], e.body[half:]} {
				_, _ = io.WriteString(writer, part)
				time.Sleep(40 * time.Millisecond)
			}
			_ = writer.Close()
		}()
		assert.Equal(t, e.want, e.send(t, srv, h2, reader).status)
		next := e.send(t, srv, h2, strings.NewReader(e.body))
		assert.Equal(t, e.want, next.status, "the next request")
		assert.True(t, next.reused, "on the same connection")
	})
}

// middleware is a ResponseWriter of an application. It hides from net/http
// that the body was too large.
type middleware struct{ http.ResponseWriter }

func (m middleware) Unwrap() http.ResponseWriter { return m.ResponseWriter }

// Not parallel: it measures time.
func TestEveryHandlerClosesTheConnectionAfterAnOversizedBody(t *testing.T) {
	// net/http lingers for 500 ms on a connection it closes with input
	// unread, and Close waits for it: once at the end, not per handler.
	atTheEnd := t.Cleanup
	for _, e := range endpoints(t, 5*time.Second) {
		t.Run(e.name, func(t *testing.T) {
			// One byte more than the handler reads, and less than announced:
			// net/http waits only for a short rest.
			want, sent := http.StatusRequestEntityTooLarge, 1<<20+1
			switch {
			case strings.HasPrefix(e.name, "relay "):
				want, sent = http.StatusBadRequest, 64<<10+1
			case e.name == "business token":
				sent = 64<<10 + 1
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				e.handler.ServeHTTP(middleware{w}, r)
			}))
			conn, err := net.Dial("tcp", srv.Listener.Addr().String())
			require.NoError(t, err)
			atTheEnd(srv.Close)
			defer conn.Close()
			require.NoError(t, conn.SetDeadline(time.Now().Add(10*time.Second)))
			start := time.Now()
			var head strings.Builder
			fmt.Fprintf(&head, "%s %s HTTP/1.1\r\nHost: test\r\nContent-Length: %d\r\n", e.method, e.path, sent+100)
			require.NoError(t, e.header.Write(&head))
			go func() { _, _ = io.WriteString(conn, head.String()+"\r\n"+strings.Repeat(" ", sent)) }()
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			assert.Equal(t, want, resp.StatusCode)
			assert.True(t, resp.Close, "Connection: close")
			assert.Less(t, time.Since(start), 2*time.Second, "it does not wait for the rest")
		})
	}
}
