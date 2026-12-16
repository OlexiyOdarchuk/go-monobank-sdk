package monobank

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Request values used as markers: none may appear in an error string
// or in a log record at Info or above.
const (
	markAccount = "acc-MARK-42"
	markQuery   = "qv-MARK-77"
	markPath    = "/personal/statement/" + markAccount + "/1700000000/1700086400?x=" + markQuery
	wantRoute   = "/personal/statement/{account}/{from}/{to}"
)

func assertNoMarks(t *testing.T, s string) {
	t.Helper()
	for _, m := range []string{markAccount, markQuery, "1700000000", "1700086400"} {
		assert.NotContains(t, s, m)
	}
}

func TestRouteTemplate(t *testing.T) {
	cases := map[string]string{
		"/personal/statement/abc/1/2":                        wantRoute,
		"/personal/statement/abc/1":                          "/personal/statement/{account}/{from}",
		"/ext/v1/accounts/UA213223130000026007233566001":     "/ext/v1/accounts/{iban}",
		"/ext/v1/accounts/UA213223130000026007233566001/x":   "/ext/v1/accounts/{id}/x",
		"/ext/v2/payments/credit-transfers/p1/status":        "/ext/v2/payments/{product}/{payment}/status",
		"/new/Thing42/items/":                                "/new/{id}/items/",
		"/ext/v1/payments/salary/registries/r-1/status":      "/ext/v1/payments/salary/registries/{id}/status",
		"/ext/v2/consents/account-access/c-1/authorisations": "/ext/v2/consents/account-access/{consent}/authorisations",
	}
	for in, want := range cases {
		assert.Equal(t, want, routeTemplate(in), in)
	}
	// Paths with no values come out as they are.
	for _, p := range []string{"/", "/personal/client-info", "/api/merchant/t2p/terminal/list", "/api/merchant/invoice/status"} {
		assert.Equal(t, p, routeTemplate(p))
	}
}

func TestAPIError_showsRouteTemplate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorDescription":"bad"}`))
	}))
	defer srv.Close()

	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
	err := c.Do(req, nil)
	require.Error(t, err)

	assertNoMarks(t, err.Error())
	assert.Contains(t, err.Error(), "GET "+srv.URL+wantRoute+": HTTP 400")

	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, srv.URL+markPath, apiErr.URL, "URL keeps the request URL")
}

func TestAPIError_transientShowsRouteTemplate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetry(2, time.Millisecond, time.Millisecond))
	req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
	err := c.Do(req, nil)
	require.Error(t, err)
	assertNoMarks(t, err.Error())
}

func TestDo_transportErrorShowsRouteTemplate(t *testing.T) {
	c := New(
		WithBaseURL("http://127.0.0.1:1"), // closed port
		WithHTTPClient(&http.Client{Timeout: time.Second}),
		WithRetry(1, time.Millisecond, time.Millisecond),
	)
	req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
	err := c.Do(req, nil)
	require.Error(t, err)

	assertNoMarks(t, err.Error())
	assert.Contains(t, err.Error(), "http://127.0.0.1:1"+wantRoute)
	var ue *url.Error
	require.ErrorAs(t, err, &ue, "the *url.Error stays in the chain")
	assert.Equal(t, "Get", ue.Op)
}

func TestDo_transportErrorKeepsCause(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := New(WithBaseURL("http://127.0.0.1:1"), WithRetry(1, time.Millisecond, time.Millisecond))
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, markPath, http.NoBody)
	err := c.Do(req, nil)
	require.ErrorIs(t, err, context.Canceled)
	assertNoMarks(t, err.Error())
}

func TestWithLogger_infoAndAboveShowRouteTemplate(t *testing.T) {
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/next/"+markAccount+"?y="+markQuery, http.StatusFound)
	}))
	defer redirSrv.Close()
	stopRedirects := redirSrv.Client()
	stopRedirects.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("redirects disabled")
	}

	cases := []struct {
		name string
		opts []Option
	}{
		{"transport error", []Option{
			WithBaseURL("http://127.0.0.1:1"),
			WithHTTPClient(&http.Client{Timeout: time.Second}),
		}},
		// A doer that is not an *http.Client keeps its own redirect
		// policy, so the redirect error names the new target.
		{"redirect target", []Option{
			WithBaseURL(redirSrv.URL),
			WithHTTPDoer(doerFunc(stopRedirects.Do)),
		}},
		{"custom doer", []Option{
			WithBaseURL("http://127.0.0.1:1"),
			WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
				return nil, fmt.Errorf("proxy refused %s (path %s, query %s)", r.URL, r.URL.Path, r.URL.RawQuery)
			})),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
			opts := append([]Option{WithLogger(logger), WithRetry(1, time.Millisecond, time.Millisecond)}, tc.opts...)
			c := New(opts...)

			req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
			require.Error(t, c.Do(req, nil))

			out := buf.String()
			require.Contains(t, out, "monobank: http error")
			assert.Contains(t, out, `"level":"WARN"`)
			assert.Contains(t, out, wantRoute)
			assertNoMarks(t, out)
		})
	}
}

func TestWithLogger_debugOmitsQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithLogger(logger))
	req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
	require.NoError(t, c.Do(req, nil))

	out := buf.String()
	assert.Contains(t, out, "monobank: sending request")
	assert.Contains(t, out, markAccount, "Debug keeps the path, as documented")
	assert.NotContains(t, out, markQuery)
}

// The returned error has no request values whatever the transport or
// doer put in its text, and errors.Is / errors.As still reach the
// original error.
func TestDo_returnedErrorOmitsRequestValues(t *testing.T) {
	cases := []struct {
		name string
		opt  Option
	}{
		{"round tripper names the URL", WithRoundTripper(roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("%s %s giving up after 3 attempt(s)", r.Method, r.URL)
		}))},
		{"doer names the URL", WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("proxy refused: %s", r.URL)
		}))},
		{"doer wraps a url.Error", WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("proxy: %w", &url.Error{Op: "Get", URL: r.URL.String(), Err: context.DeadlineExceeded})
		}))},
		{"doer names one path segment", WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("account %s rejected", strings.Split(r.URL.Path, "/")[3])
		}))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := New(WithBaseURL("http://127.0.0.1:1"), WithRetry(1, time.Millisecond, time.Millisecond), tc.opt)
			req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
			err := c.Do(req, nil)
			require.Error(t, err)
			assertNoMarks(t, err.Error())
		})
	}

	t.Run("errors.Is and errors.As reach the original", func(t *testing.T) {
		c := New(WithBaseURL("http://127.0.0.1:1"), WithRetry(1, time.Millisecond, time.Millisecond), cases[2].opt)
		req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
		err := c.Do(req, nil)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		var ue *url.Error
		require.ErrorAs(t, err, &ue)
		assert.Contains(t, ue.URL, markAccount, "the original error keeps the URL for code that asks for it")
	})
}

func TestDo_returnedErrorKeepsTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()

	hc := srv.Client()
	hc.Timeout = 20 * time.Millisecond
	c := New(WithBaseURL(srv.URL), WithHTTPClient(hc), WithRetry(1, time.Millisecond, time.Millisecond))
	req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
	err := c.Do(req, nil)
	require.Error(t, err)
	assertNoMarks(t, err.Error())

	te, ok := err.(interface{ Timeout() bool }) //nolint:errorlint // the top-level method is what is checked
	require.True(t, ok)
	assert.True(t, te.Timeout())
	var ne net.Error
	require.ErrorAs(t, err, &ne)
	assert.True(t, ne.Timeout())
	var ue *url.Error
	require.ErrorAs(t, err, &ue)
}

// A route with values only in the query keeps its endpoint name.
func TestDo_queryOnlyRouteKeepsEndpointName(t *testing.T) {
	const invoice = "inv-MARK-9"
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	c := New(WithBaseURL("http://127.0.0.1:1"), WithRetry(1, time.Millisecond, time.Millisecond), WithLogger(logger))
	req, _ := http.NewRequest(http.MethodGet, "/api/merchant/invoice/status?invoiceId="+invoice, http.NoBody)
	err := c.Do(req, nil)
	require.Error(t, err)

	for _, text := range []string{err.Error(), buf.String()} {
		assert.Contains(t, text, "http://127.0.0.1:1/api/merchant/invoice/status")
		assert.NotContains(t, text, invoice)
		assert.NotContains(t, text, redactedPart)
	}
}

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }
