package installment

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// apiCall is one method of the client. A read is repeated, a write is sent
// once.
type apiCall struct {
	read   bool
	path   string
	answer string // a good one; the status is ok
	ok     int
	call   func(context.Context, *Client) error
}

func errorOf[T any](_ T, err error) error { return err }

// apiCalls has every method of [API]; TestAPICallsAreAllMethods checks it.
func apiCalls() map[string]apiCall {
	const (
		state = `{"order_id":"o","state":"IN_PROCESS"}`
		phone = "+380501234561"
		id    = "fa4a8249-336e-4e6d-9b85-79bc8be62377"
	)
	products := []Product{{Name: "a", Count: 1, Sum: NewMoney(1, 0)}}
	letter := &OrderDataRequest{OrderID: "o"}
	cart := &CreateQRCartRequest{QRID: "q", StoreOrderID: id, Products: products, ResultCallback: "https://shop.example/cb"}
	const ok, created = http.StatusOK, http.StatusCreated

	return map[string]apiCall{
		"CreateOrder": {false, "/api/order/create", `{"order_id":"o"}`, created, func(ctx context.Context, c *Client) error {
			return errorOf(c.CreateOrder(ctx, &CreateOrderRequest{
				StoreOrderID: "s", ClientPhone: phone, TotalSum: NewMoney(1, 0), Products: products,
				Invoice:           CreateOrderInvoice{Number: "n", Date: "2024-01-15", Source: SourceStore},
				AvailablePrograms: []Program{{AvailablePartsCount: []int{3}}},
			}))
		}},
		"ConfirmOrder": {false, "/api/order/confirm", state, ok, func(ctx context.Context, c *Client) error { return errorOf(c.ConfirmOrder(ctx, "o")) }},
		"RejectOrder":  {false, "/api/order/reject", state, ok, func(ctx context.Context, c *Client) error { return errorOf(c.RejectOrder(ctx, "o")) }},
		"ReturnOrder": {false, "/api/order/return", `{"status":"OK"}`, ok, func(ctx context.Context, c *Client) error {
			return errorOf(c.ReturnOrder(ctx, &ReturnRequest{OrderID: "o", StoreReturnID: "r", Sum: NewMoney(1, 0)}))
		}},
		"CreateQRCartWithResponse": {false, "/api/v1/qr/cart", `{"id":"o"}`, created, func(ctx context.Context, c *Client) error {
			return errorOf(c.CreateQRCartWithResponse(ctx, cart))
		}},
		"CreateQRCart": {false, "/api/v1/qr/cart", `{"id":"o"}`, created, func(ctx context.Context, c *Client) error { return c.CreateQRCart(ctx, cart) }},
		"CancelQRCart": {false, "/api/v1/qr/cart/cancel", ``, ok, func(ctx context.Context, c *Client) error { return c.CancelQRCart(ctx, "q") }},

		"OrderState": {true, "/api/order/state", state, ok, func(ctx context.Context, c *Client) error { return errorOf(c.OrderState(ctx, "o")) }},
		"OrderInfo":  {true, "/api/order/info", `{"iban":"i"}`, ok, func(ctx context.Context, c *Client) error { return errorOf(c.OrderInfo(ctx, "o")) }},
		"OrderData":  {true, "/api/order/data", `{"iban":"i"}`, ok, func(ctx context.Context, c *Client) error { return errorOf(c.OrderData(ctx, "o")) }},
		"CheckPaid":  {true, "/api/order/check/paid", `{"fully_paid":true}`, ok, func(ctx context.Context, c *Client) error { return errorOf(c.CheckPaid(ctx, "o")) }},
		"GuaranteeLetterPDF": {true, "/api/order/guarantee/letter", `%PDF-1.7`, ok, func(ctx context.Context, c *Client) error {
			return errorOf(c.GuaranteeLetterPDF(ctx, letter))
		}},
		"GuaranteeLetterData": {true, "/api/order/data/for/guarantee/letter", `{"header":{"request_id":"r"}}`, ok, func(ctx context.Context, c *Client) error {
			return errorOf(c.GuaranteeLetterData(ctx, letter))
		}},
		"GuaranteeLetterDataV2": {true, "/api/v2/order/data/for/guarantee/letter", `{"header":{"request_id":"r"}}`, ok, func(ctx context.Context, c *Client) error {
			return errorOf(c.GuaranteeLetterDataV2(ctx, letter))
		}},
		"ValidateClient": {true, "/api/v2/client/validate", `{"found":true}`, ok, func(ctx context.Context, c *Client) error {
			return errorOf(c.ValidateClient(ctx, phone))
		}},
		"ValidateClientLegacy": {true, "/api/client/validate", `{"found":true}`, ok, func(ctx context.Context, c *Client) error {
			return errorOf(c.ValidateClientLegacy(ctx, phone))
		}},
		"DailyReport": {true, "/api/store/report", `{"orders":[]}`, ok, func(ctx context.Context, c *Client) error {
			return errorOf(c.DailyReport(ctx, "2024-01-15"))
		}},
	}
}

func TestAPICallsAreAllMethods(t *testing.T) {
	calls := apiCalls()
	api := reflect.TypeFor[API]()
	for i := range api.NumMethod() {
		assert.Contains(t, calls, api.Method(i).Name)
	}
	assert.Len(t, calls, api.NumMethod())
}

// answer is what the bank does with one attempt.
type answer = func(*http.Request) (*http.Response, error)

// bank is a fake transport: it answers the attempts of one call in turn, the
// last answer again when they run out, and keeps what it got.
type bank struct {
	answers []answer
	sent    []string // path, headers and body of each attempt
	pauses  []time.Duration
	closed  int // answers whose body was closed
}

func (b *bank) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	b.sent = append(b.sent, r.URL.Path+" "+r.Header.Get(HeaderStoreID)+" "+r.Header.Get(HeaderSignature)+" "+string(body))

	resp, err := b.answers[min(len(b.sent), len(b.answers))-1](r)
	if err == nil {
		resp.Body = countClose{resp.Body, &b.closed}
	}

	return resp, err
}

type countClose struct {
	io.Reader
	n *int
}

func (c countClose) Close() error {
	*c.n++

	return nil
}

// The body of each attempt's answer is closed, or the connections would leak.
func TestEveryAttemptClosesItsBody(t *testing.T) {
	for name, c := range apiCalls() {
		for fault, failure := range map[string]answer{"503": status(503, "{}"), "cut off": brokenBody(503), "400": status(400, "{}")} {
			b := &bank{answers: []answer{failure, failure, status(c.ok, c.answer)}}
			_ = c.call(t.Context(), b.client(t))
			assert.Equal(t, len(b.sent), b.closed, "%s %s", name, fault)
		}
	}
}

// net/http refuses a nil context, and so its error is what the caller gets.
func TestNilContextIsAnError(t *testing.T) {
	for name, c := range apiCalls() {
		b := &bank{}
		var ctx context.Context
		require.NotPanics(t, func() {
			require.EqualError(t, c.call(ctx, b.client(t)), "installment: build request: net/http: nil Context", name)
		}, name)
		assert.Empty(t, b.sent)
	}
}

// client returns a client of b whose pauses are recorded, not waited for.
func (b *bank) client(t *testing.T, opts ...Option) *Client {
	t.Helper()
	c, err := New("store", "secret", append([]Option{WithHTTPClient(&http.Client{Transport: b})}, opts...)...)
	require.NoError(t, err)
	c.retry.Sleep = func(ctx context.Context, d time.Duration) error {
		b.pauses = append(b.pauses, d)

		return ctx.Err()
	}

	return c
}

func status(code int, body string, retryAfter ...string) answer {
	return func(r *http.Request) (*http.Response, error) {
		h := http.Header{"Trace-Id": {"tr"}}
		if len(retryAfter) > 0 {
			h["Retry-After"] = retryAfter
		}

		return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	}
}

var errRefused = errors.New("connection refused")

func refused(*http.Request) (*http.Response, error) { return nil, errRefused }

// brokenBody is an answer whose body breaks off.
func brokenBody(code int) answer { return cutAfter(code, `{"a"`) }

func cutAfter(code int, body string) answer {
	return func(r *http.Request) (*http.Response, error) {
		resp, err := status(code, "")(r)
		resp.Body = io.NopCloser(io.MultiReader(strings.NewReader(body), errReader{}))

		return resp, err
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// The spec advises repeating after a 5xx and not after a 4xx; 429 is the one
// 4xx that passes by itself.
func TestTemporaryFailure_readsAreRepeatedAndWritesAreNot(t *testing.T) {
	temporary := map[string]answer{
		"429": status(429, `{"message":"m"}`), "500": status(500, `{"message":"m"}`), "502": status(502, "<html>"),
		"503": status(503, ""), "504": status(504, ""), "599": status(599, ""), "transport": refused, "503 cut off": brokenBody(503),
	}
	for name, c := range apiCalls() {
		for fault, failure := range temporary {
			t.Run(name+"/"+fault, func(t *testing.T) {
				b := &bank{answers: []answer{failure}}
				err := c.call(t.Context(), b.client(t))
				require.Error(t, err)
				require.NotErrorIs(t, err, ErrIncompleteResponse)
				want := 1
				if c.read {
					want = 3
				}
				require.Len(t, b.sent, want)
				assert.Len(t, b.pauses, want-1)
				assert.True(t, strings.HasPrefix(b.sent[0], c.path+" store "), b.sent[0])
				assert.Len(t, slices.Compact(slices.Clone(b.sent)), 1, "every attempt sends the same signed request")
				if fault == "transport" {
					assert.ErrorIs(t, err, errRefused)
				}
				if fault == "429" {
					apiErr, ok := err.(*APIError) //nolint:errorlint // the type as it was without retries
					require.True(t, ok, "%T", err)
					assert.Equal(t, &APIError{StatusCode: 429, Message: "m", TraceID: "tr", Route: c.path}, apiErr)
				}

				// The answer after the failures is the result.
				b = &bank{answers: []answer{failure, failure, status(c.ok, c.answer)}}
				err = c.call(t.Context(), b.client(t))
				if c.read {
					require.NoError(t, err)
				} else {
					require.Error(t, err)
				}
				assert.Len(t, b.sent, want)
			})
		}
	}
}

func TestFinalAnswers_areNotAskedForAgain(t *testing.T) {
	for name, c := range apiCalls() {
		for _, code := range []int{302, 400, 401, 403, 404, 409, 501, 505} {
			b := &bank{answers: []answer{status(code, "")}}
			var apiErr *APIError
			require.ErrorAs(t, c.call(t.Context(), b.client(t)), &apiErr, name)
			assert.Equal(t, code, apiErr.StatusCode)
			assert.Len(t, b.sent, 1, "%s %d", name, code)
		}
		// The bank did its part: a body that is no answer is returned at once.
		if name == "CreateQRCart" || name == "CancelQRCart" {
			continue // the body is not decoded
		}
		b := &bank{answers: []answer{status(c.ok, "<html>")}}
		require.ErrorIs(t, c.call(t.Context(), b.client(t)), ErrIncompleteResponse, name)
		assert.Len(t, b.sent, 1, name)
	}
}

// An answer that breaks off is asked for again if the call only reads. The
// error of one that changes something says that it may have been done.
func TestBrokenAnswer(t *testing.T) {
	for name, c := range apiCalls() {
		b := &bank{answers: []answer{brokenBody(c.ok)}}
		err := c.call(t.Context(), b.client(t))
		require.ErrorIs(t, err, ErrIncompleteResponse, name)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF, name)
		want := 1
		if c.read {
			want = 3
		}
		assert.Len(t, b.sent, want, name)
		said := strings.Count(err.Error(), "; the operation may have been done") + strings.Count(err.Error(), "; the bank may have ")
		if c.read {
			assert.Zero(t, said, "%s: %v", name, err)
		} else {
			assert.Equal(t, 1, said, "%s: %v", name, err)
		}

		b = &bank{answers: []answer{brokenBody(c.ok), status(c.ok, c.answer)}}
		err = c.call(t.Context(), b.client(t))
		assert.Equal(t, c.read, err == nil, "%s: %v", name, err)

		if strings.HasPrefix(c.answer, "{") { // whole JSON, then the break
			b = &bank{answers: []answer{cutAfter(c.ok, c.answer)}}
			require.NoError(t, c.call(t.Context(), b.client(t)), name)
			assert.Len(t, b.sent, 1, name)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	b := &bank{answers: []answer{func(r *http.Request) (*http.Response, error) { cancel(); return brokenBody(200)(r) }}}
	err := readCalls()["JSON"].call(ctx, b.client(t))
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.NotContains(t, err.Error(), "while waiting to retry")
	assert.Len(t, b.sent, 1)
}

func readCalls() map[string]apiCall {
	calls := apiCalls()

	return map[string]apiCall{"JSON": calls["OrderState"], "PDF": calls["GuaranteeLetterPDF"]}
}

func TestRetryPauses(t *testing.T) {
	for name, c := range readCalls() {
		t.Run(name, func(t *testing.T) {
			one := func(a answer, opts ...Option) (*bank, error) {
				b := &bank{answers: []answer{a}}

				return b, c.call(t.Context(), b.client(t, opts...))
			}
			// 500 ms doubled each time, of which a half is random.
			for range 20 {
				b, _ := one(status(503, ""))
				require.Len(t, b.pauses, 2)
				assert.GreaterOrEqual(t, b.pauses[0], 250*time.Millisecond)
				assert.LessOrEqual(t, b.pauses[0], 500*time.Millisecond)
				assert.GreaterOrEqual(t, b.pauses[1], 500*time.Millisecond)
				assert.LessOrEqual(t, b.pauses[1], time.Second)
			}
			var apiErr *APIError
			b, err := one(status(429, "", "30"))
			assert.Equal(t, []time.Duration{30 * time.Second, 30 * time.Second}, b.pauses)
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, 30*time.Second, apiErr.RetryAfter)
			// Longer than the longest pause: the caller gets the wait.
			b, err = one(status(503, "", "31"))
			assert.Empty(t, b.pauses)
			assert.Len(t, b.sent, 1)
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, 31*time.Second, apiErr.RetryAfter)

			b, _ = one(status(503, "", "31"), WithRetry(5, 0, time.Minute))
			assert.Equal(t, slices.Repeat([]time.Duration{31 * time.Second}, 4), b.pauses)
			b, _ = one(refused, WithRetry(2, time.Hour, time.Minute))
			require.Len(t, b.pauses, 1)
			assert.LessOrEqual(t, b.pauses[0], time.Minute)
			assert.GreaterOrEqual(t, b.pauses[0], 30*time.Second)
			for _, attempts := range []int{1, -1} {
				b, err = one(status(503, ""), WithRetry(attempts, 0, 0))
				assert.Len(t, b.sent, 1)
				assert.Equal(t, "installment: 503 (trace=tr)", err.Error())
			}
			b, _ = one(status(503, ""), WithRetry(1, 0, 0), WithRetry(0, 0, 0))
			assert.Len(t, b.sent, 1+len(b.pauses))
		})
	}
	// A write reports the wait too: the caller decides on the repeat.
	b := &bank{answers: []answer{status(429, "", "7")}}
	_, err := b.client(t).ConfirmOrder(t.Context(), "o")
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, APIError{StatusCode: 429, TraceID: "tr", RetryAfter: 7 * time.Second, Route: "/api/order/confirm"}, *apiErr)
}

func TestRetry_staysWithinTheContext(t *testing.T) {
	for name, c := range readCalls() {
		t.Run(name, func(t *testing.T) {
			// The pause would outlive the deadline, so it is not begun.
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			b := &bank{answers: []answer{status(503, "", "20")}}
			err := c.call(ctx, b.client(t))
			assert.Len(t, b.sent, 1)
			assert.Empty(t, b.pauses)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			var apiErr *APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, 503, apiErr.StatusCode)

			// The context ends during an attempt, or before it answers.
			for _, last := range []answer{refused, status(503, "")} {
				ctx, cancel := context.WithCancel(t.Context())
				b = &bank{answers: []answer{func(r *http.Request) (*http.Response, error) {
					cancel()

					return last(r)
				}}}
				require.Error(t, c.call(ctx, b.client(t)))
				assert.Len(t, b.sent, 1)
				assert.Empty(t, b.pauses)
			}

			// It ends during the pause.
			ctx2, cancel2 := context.WithCancel(t.Context())
			b = &bank{answers: []answer{status(503, "")}}
			cli := b.client(t)
			cli.retry.Sleep = func(ctx context.Context, _ time.Duration) error {
				cancel2()

				return ctx.Err()
			}
			err = c.call(ctx2, cli)
			assert.Len(t, b.sent, 1)
			require.ErrorIs(t, err, context.Canceled)
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, "context canceled while waiting to retry: installment: 503 (trace=tr)", err.Error())
		})
	}
}

// The error of a cancelled call is the one it was without retries.
func TestRetry_cancelledAttemptKeepsItsError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	b := &bank{answers: []answer{func(r *http.Request) (*http.Response, error) {
		cancel()

		return nil, r.Context().Err()
	}}}
	_, err := b.client(t).OrderState(ctx, "o")
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, `installment: do request: Post "`+BaseURLProduction+`/api/order/state": context canceled`, err.Error())
}

// The timeout of the caller's client is the one of an attempt.
func TestRetry_clientTimeoutIsPerAttempt(t *testing.T) {
	b := &bank{}
	b.answers = []answer{
		func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()

			return nil, r.Context().Err()
		},
		status(200, `{"order_id":"o","state":"SUCCESS"}`),
	}
	c := b.client(t, WithHTTPClient(&http.Client{Transport: b, Timeout: 20 * time.Millisecond}))
	got, err := c.OrderState(t.Context(), "o")
	require.NoError(t, err)
	assert.Equal(t, StateSuccess, got.State)
	assert.Len(t, b.sent, 2)
}

func TestNew_retriesByDefault(t *testing.T) {
	c, err := New("store", "secret")
	require.NoError(t, err)
	assert.Equal(t, 3, c.retry.MaxAttempts)
	assert.Equal(t, 500*time.Millisecond, c.retry.BaseDelay)
	assert.Equal(t, 30*time.Second, c.retry.MaxDelay)
}

// With a real connection: the body is sent whole each time.
func TestRetry_overHTTP(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		bodies = append(bodies, string(b))
		if len(bodies) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}
		_, _ = w.Write([]byte(`{"fully_paid":true}`))
	}))
	defer srv.Close()
	c, err := New("store", "secret", WithBaseURL(srv.URL), WithRetry(3, time.Millisecond, time.Millisecond))
	require.NoError(t, err)
	paid, err := c.CheckPaid(t.Context(), "o")
	require.NoError(t, err)
	assert.True(t, paid.FullyPaid)
	assert.Equal(t, slices.Repeat([]string{`{"order_id":"o"}`}, 3), bodies)
}
