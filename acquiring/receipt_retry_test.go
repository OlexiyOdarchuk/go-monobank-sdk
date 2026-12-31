package acquiring_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/refusedtest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// receiptServer answers 502 once, then 200, and counts the requests.
func receiptServer(t *testing.T, opts ...monobank.Option) (*acquiring.Client, *atomic.Int32) {
	t.Helper()

	return flakyServer(t, http.MethodGet, "/api/merchant/invoice/receipt", `{"file":"cGRm"}`, opts...)
}

// flakyServer answers 502 to the first request to method and path,
// then 200 with body, and counts the requests.
func flakyServer(t *testing.T, method, path, body string, opts ...monobank.Option) (*acquiring.Client, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := monobanktest.NewServer(t)
	seq := monobanktest.Sequence(
		monobanktest.Status(http.StatusBadGateway),
		monobanktest.JSON(body),
	)
	srv.Handle(method, path,
		monobanktest.ResponderFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			seq.RespondHTTP(w, r)
		}))
	opts = append([]monobank.Option{srv.Option(),
		monobank.WithRetry(3, time.Millisecond, time.Millisecond)}, opts...)
	cli := acquiring.New("tok", opts...)

	return cli, &n
}

// sendOnce lists every acquiring GET and DELETE that is not safe to
// repeat, so it is sent once; sendOnceMoney has the POST requests. Add
// an endpoint here when marking it.
var sendOnce = []onceCase{
	// The email variant makes the bank send a letter, so a retry after
	// a 502 the bank had already acted on would send the customer a
	// second one.
	{"Receipt with email", http.MethodGet, "/api/merchant/invoice/receipt", `{"file":"cGRm"}`, func(c *acquiring.Client) error {
		_, err := c.Receipt(context.Background(), "inv-1", "buyer@example.com")

		return err
	}},
	// A 502 can arrive after the bank has removed the card, and a retry
	// would then report a deletion that worked as a failure.
	{"DeleteCard of a wallet card", http.MethodDelete, "/api/merchant/wallet/card", `{}`, func(c *acquiring.Client) error {
		return c.DeleteCard(context.Background(), "tok-1")
	}},
}

// Each marked endpoint reaches the server once after a 502, also with
// WithUnsafeRetries, which covers the other POST and PATCH requests.
func TestSendOnceEndpoints(t *testing.T) {
	for _, tc := range append(sendOnceMoney(), sendOnce...) {
		for _, unsafe := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/unsafe=%t", tc.name, unsafe), func(t *testing.T) {
				cli, n := flakyServer(t, tc.method, tc.path, tc.body, monobank.WithUnsafeRetries(unsafe))

				err := tc.call(cli)
				var apiErr *monobank.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				assert.Equal(t, int32(1), n.Load())
			})
		}
	}
}

func TestReceipt_withoutEmailIsRetried(t *testing.T) {
	cli, n := receiptServer(t)

	out, err := cli.Receipt(context.Background(), "inv-1", "")
	require.NoError(t, err)
	assert.Equal(t, "cGRm", out.File)
	assert.Equal(t, int32(2), n.Load())
}

// After an answer that does not say whether the bank acted, the letter may
// have been sent; a refusal says that it was not (#633).
func TestReceipt_letterMayHaveBeenSent(t *testing.T) {
	const note = "the letter may have been sent"
	hang := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	drop := func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	cut := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "42")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "{")
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		}
	}
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	for name, tc := range map[string]struct {
		answer http.HandlerFunc
		noted  bool
	}{
		"408": {status(408), true}, "500": {status(500), true}, "502": {status(502), true}, "599": {status(599), true},
		"202": {status(202), true}, "204": {status(204), true}, "304": {status(304), true},
		"lost": {drop, true}, "timeout": {hang, true}, "cut 200": {cut(200), true}, "cut 502": {cut(502), true},
		"400": {status(400), false}, "403": {status(403), false}, "404": {status(404), false},
		"429": {status(429), false}, "499": {status(499), false}, "cut 403": {cut(403), false},
	} {
		for _, email := range []string{"me@mail.com", ""} {
			srv := httptest.NewServer(tc.answer)
			h := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
			if name == "timeout" {
				h.Timeout = 100 * time.Millisecond
			}
			c := acquiring.New("tok", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(h), monobank.WithRetry(1, 0, 0))
			_, err := c.Receipt(t.Context(), "p2_x", email)
			h.CloseIdleConnections()
			srv.Close()
			require.Error(t, err, name)
			want := 0
			if tc.noted && email != "" {
				want = 1
			}
			assert.Equal(t, want, strings.Count(err.Error(), note), "%s, %q: %v", name, email, err)
			assert.Equal(t, want == 1, monobank.MayHaveBeenDone(err), "%s, %q: %v", name, email, err)
		}
	}

	c := acquiring.New("tok", monobank.WithBaseURL("https://bank.example"),
		monobank.WithHTTPClient(refusedtest.After(0)), monobank.WithRetry(1, 0, 0))
	_, err := c.Receipt(t.Context(), "p2_x", "me@mail.com")
	require.ErrorIs(t, err, syscall.ECONNREFUSED)
	require.True(t, monobank.NotSent(err), "%v", err)
	assert.NotContains(t, err.Error(), note)
}
