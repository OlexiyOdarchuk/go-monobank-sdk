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
		"/tenant42/v2/personal/statement/abc/1/2":            "/{id}/v2" + wantRoute, // a base path
		"/personal/statement/abc/1/2":                        wantRoute,
		"/personal/statement/abc/1":                          "/personal/statement/{account}/{from}",
		"/ext/v1/accounts/UA213223130000026007233566001":     "/ext/v1/accounts/{iban}",
		"/ext/v1/accounts/UA213223130000026007233566001/x":   "/ext/v1/accounts/{id}/x",
		"/ext/v2/payments/credit-transfers/p1/status":        "/ext/v2/payments/{product}/{payment}/status",
		"/new/Thing42/items/":                                "/new/{id}/items/",
		"/ext/v1/payments/salary/registries/r-1/status":      "/ext/v1/payments/salary/registries/{id}/status",
		"/ext/v1/salary-contacts/search":                     "/ext/v1/salary-contacts/search",
		"/ext/v1/salary-contacts/batch":                      "/ext/v1/salary-contacts/batch",
		"/ext/v1/salary-contacts/searches":                   "/ext/v1/salary-contacts/{id}",
		"/ext/v2/payments/salary/registries":                 "/ext/v2/payments/salary/registries",
		"/proxy/ext/v2/payments/salary/registries":           "/proxy/ext/v2/payments/salary/registries",
		"/ext/v2/payments/salary/registries/finalize":        "/ext/v2/payments/salary/registries/finalize",
		"/ext/v2/payments/instant-transfers/p1":              "/ext/v2/payments/{product}/{payment}",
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

func TestLoggedURLIsSingleLine(t *testing.T) {
	cases := []struct {
		name         string
		u            url.URL
		wantTemplate string
	}{
		{
			name:         "ordinary",
			u:            url.URL{Scheme: "https", Host: "api.monobank.ua", Path: "/personal/statement/abc/1/2", RawQuery: "x=1"},
			wantTemplate: "https://api.monobank.ua" + wantRoute,
		},
		{
			name:         "line breaks in host",
			u:            url.URL{Scheme: "https", Host: "a\r\nb\nc\rd", Path: "/personal/client-info"},
			wantTemplate: "https://abcd/personal/client-info",
		},
		{
			name:         "line breaks in scheme",
			u:            url.URL{Scheme: "ht\r\ntps", Host: "host", Path: "/personal/client-info"},
			wantTemplate: "https://host/personal/client-info",
		},
		{
			name:         "line breaks in path",
			u:            url.URL{Scheme: "https", Host: "host", Path: "/a\r\nb"},
			wantTemplate: "https://host/{id}",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantTemplate, templateURL(&tc.u))
		})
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

func TestWithLogger_debugShowsRouteTemplate(t *testing.T) {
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
	assert.Contains(t, out, "monobank: http response")
	assert.Equal(t, 2, strings.Count(out, "url="+srv.URL+wantRoute))
	assertNoMarks(t, out)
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

	t.Run("errors.Is and errors.As reach the chain", func(t *testing.T) {
		c := New(WithBaseURL("http://127.0.0.1:1"), WithRetry(1, time.Millisecond, time.Millisecond), cases[2].opt)
		req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
		err := c.Do(req, nil)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		var ue *url.Error
		require.ErrorAs(t, err, &ue)
		assert.Equal(t, "http://127.0.0.1:1"+wantRoute, ue.URL)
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

// walkChain calls fn on err and on every error it unwraps to.
func walkChain(err error, fn func(error)) {
	if err == nil {
		return
	}
	fn(err)
	switch x := err.(type) { //nolint:errorlint // walks the chain by hand
	case interface{ Unwrap() []error }:
		for _, e := range x.Unwrap() {
			walkChain(e, fn)
		}
	case interface{ Unwrap() error }:
		walkChain(x.Unwrap(), fn)
	}
}

// No error anywhere in the returned chain has request values: error
// trackers report the text of each one.
func TestDo_errorChainOmitsRequestValues(t *testing.T) {
	cases := []struct {
		name string
		opt  Option
	}{
		{"default transport", WithHTTPClient(&http.Client{Timeout: time.Second})},
		{"round tripper", WithRoundTripper(roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("%s %s giving up after 3 attempt(s)", r.Method, r.URL)
		}))},
		{"doer wraps a url.Error", WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			inner := fmt.Errorf("dial for %s: %w", r.URL.Path, context.DeadlineExceeded)
			return nil, fmt.Errorf("proxy: %w", &url.Error{Op: "Get", URL: r.URL.String(), Err: inner})
		}))},
		{"doer joins errors", WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			return nil, errors.Join(fmt.Errorf("first try %s", r.URL), &url.Error{Op: "Get", URL: r.URL.String(), Err: context.Canceled})
		}))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := New(WithBaseURL("http://127.0.0.1:1"), WithRetry(1, time.Millisecond, time.Millisecond), tc.opt)
			req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
			err := c.Do(req, nil)
			require.Error(t, err)
			levels := 0
			walkChain(err, func(e error) {
				levels++
				assertNoMarks(t, e.Error())
				if ue, ok := e.(*url.Error); ok { //nolint:errorlint // each level is checked
					assertNoMarks(t, ue.URL)
				}
			})
			assert.Greater(t, levels, 1)
		})
	}
}

// A base URL with userinfo: no level of the error shows it, whatever
// the path.
func TestDo_errorChainOmitsUserinfo(t *testing.T) {
	const (
		user = "user-MARK-5"
		pass = "pass-MARK-6"
	)
	cases := []struct {
		name string
		opt  Option
	}{
		{"default transport", WithHTTPClient(&http.Client{Timeout: time.Second})},
		{"round tripper", WithRoundTripper(roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("%s %s (%s) via %s@%s", r.Method, r.URL, r.URL.Redacted(), r.URL.User, r.URL.Host)
		}))},
		{"doer", WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			return nil, &url.Error{Op: "Get", URL: r.URL.String(), Err: fmt.Errorf("auth %s@%s", r.URL.User, r.URL.Host)}
		}))},
	}
	for pname, path := range map[string]string{"no values": "/bank/currency", "values": markPath} {
		for _, tc := range cases {
			t.Run(pname+"/"+tc.name, func(t *testing.T) {
				c := New(WithBaseURL("http://"+user+":"+pass+"@127.0.0.1:1"), WithRetry(1, time.Millisecond, time.Millisecond), tc.opt)
				req, _ := http.NewRequest(http.MethodGet, path, http.NoBody)
				err := c.Do(req, nil)
				require.Error(t, err)
				walkChain(err, func(e error) {
					assert.NotContains(t, e.Error(), "MARK")
					if ue, ok := e.(*url.Error); ok { //nolint:errorlint // each level is checked
						assert.NotContains(t, ue.URL, "MARK")
					}
				})
			})
		}
	}
}

// Userinfo is replaced where it is followed by "@": a username on its
// own, often a common word, leaves the rest of the text as it is.
func TestRedactError_userinfoInContext(t *testing.T) {
	for _, name := range []string{"api", "proxy", "user", "tcp"} {
		for _, userinfo := range []string{name, name + ":pw-MARK-9"} {
			t.Run(userinfo, func(t *testing.T) {
				u, err := url.Parse("https://" + userinfo + "@api.monobank.ua/bank/currency")
				require.NoError(t, err)
				const text = "lookup api.monobank.ua: dial tcp 10.0.0.1:443: proxy refused for user api"
				got := redactError(fmt.Errorf("%s; get %s; redacted %s; via %s@%s", text, u, u.Redacted(), u.User, u.Host), u)
				assert.Equal(t, text+"; get https://api.monobank.ua/bank/currency"+
					"; redacted https://api.monobank.ua/bank/currency; via [redacted]@api.monobank.ua", got.Error())
			})
		}
	}
}

// The default transport's error stays a *url.Error at the top, with
// its *net.OpError below.
func TestDo_transportErrorKeepsTypes(t *testing.T) {
	c := New(WithBaseURL("http://127.0.0.1:1"), WithHTTPClient(&http.Client{Timeout: time.Second}),
		WithRetry(1, time.Millisecond, time.Millisecond))
	req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
	err := c.Do(req, nil)
	require.Error(t, err)

	ue, ok := err.(*url.Error) //nolint:errorlint // the top-level type is what is checked
	require.True(t, ok, "got %T", err)
	assert.Equal(t, "http://127.0.0.1:1"+wantRoute, ue.URL)
	var oe *net.OpError
	require.ErrorAs(t, err, &oe)
}

// Replacements happen in one pass: a value that also occurs inside an
// inserted placeholder does not change it.
func TestRedactError_onePass(t *testing.T) {
	u, err := url.Parse("http://h/personal/statement/acc-MARK-42/1700000000?x=account")
	require.NoError(t, err)
	got := redactError(errors.New("id acc-MARK-42, x=account"), u)
	assert.Equal(t, "id {account}, [redacted]", got.Error())
}

// panickingError is an error whose Error panics with a marked value.
type panickingError struct{}

func (panickingError) Error() string { panic(markAccount) }

// unwrapPanickingError has a readable Error but an Unwrap that panics
// with a marked value.
type unwrapPanickingError struct{}

func (unwrapPanickingError) Error() string { return "unwrap fails" }
func (unwrapPanickingError) Unwrap() error { panic(markAccount) }

// A custom transport may return a typed nil *url.Error, which panics on
// Error and Unwrap, or an error whose Error panics. Do returns an error
// that the caller can print and walk.
func TestDo_transportErrorThatPanics(t *testing.T) {
	const (
		shown    = "https://api.monobank.ua" + wantRoute
		panicked = "error text unavailable: Error method panicked"
	)
	nilURLError := (*url.Error)(nil)
	doer := func(f func(r *http.Request) error) Option {
		return WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) { return nil, f(r) }))
	}

	cases := []struct {
		name      string
		transport Option
		want      string
	}{
		{"typed nil", doer(func(*http.Request) error { return nilURLError }), "<nil>"},
		{"wrapped typed nil", doer(func(r *http.Request) error {
			return fmt.Errorf("proxy %s: %w", r.URL, nilURLError)
		}), "proxy " + shown + ": <nil>"},
		{"url.Error around a typed nil", doer(func(r *http.Request) error {
			return &url.Error{Op: "Get", URL: r.URL.String(), Err: nilURLError}
		}), `Get "` + shown + `": <nil>`},
		{"joined typed nil", doer(func(r *http.Request) error {
			return errors.Join(fmt.Errorf("dial %s", r.URL), nilURLError)
		}), panicked},
		{"round tripper returns a typed nil", WithRoundTripper(roundTripperFunc(func(*http.Request) (*http.Response, error) {
			return nil, nilURLError
		})), `Get "` + shown + `": <nil>`},
		{"Error panics", doer(func(*http.Request) error { return panickingError{} }), panicked},
		{"url.Error around an Error that panics", doer(func(r *http.Request) error {
			return &url.Error{Op: "Get", URL: r.URL.String(), Err: panickingError{}}
		}), `Get "` + shown + `": ` + panicked},
		{"typed nil net.OpError", doer(func(*http.Request) error { return (*net.OpError)(nil) }), "<nil>"},
		{"wrapped typed nil net.DNSError", doer(func(*http.Request) error {
			return fmt.Errorf("x: %w", (*net.DNSError)(nil))
		}), "x: <nil>"},
		{"round tripper returns a typed nil net.OpError", WithRoundTripper(roundTripperFunc(func(*http.Request) (*http.Response, error) {
			return nil, (*net.OpError)(nil)
		})), `Get "` + shown + `": <nil>`},
		{"Unwrap panics", doer(func(*http.Request) error { return unwrapPanickingError{} }), "unwrap fails"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// With retries, Do itself walks the chain with errors.As.
			c := New(tc.transport, WithRetry(2, time.Millisecond, time.Millisecond))
			req, err := http.NewRequest(http.MethodGet, markPath, http.NoBody)
			require.NoError(t, err)

			require.NotPanics(t, func() { err = c.Do(req, nil) })
			require.Error(t, err)
			require.NotPanics(t, func() {
				assert.Equal(t, tc.want, err.Error())
				assert.False(t, errors.Is(err, context.Canceled))
				var ne net.Error
				if errors.As(err, &ne) {
					assert.False(t, ne.Timeout())
				}
				walkEveryLevel(err, func(e error) { assertNoMarks(t, e.Error()) })
			})
		})
	}
}

// walkEveryLevel calls visit for err and every error it wraps.
func walkEveryLevel(err error, visit func(error)) {
	if err == nil {
		return
	}
	visit(err)
	switch x := err.(type) { //nolint:errorlint // each level is visited
	case interface{ Unwrap() []error }:
		for _, e := range x.Unwrap() {
			walkEveryLevel(e, visit)
		}
	case interface{ Unwrap() error }:
		walkEveryLevel(x.Unwrap(), visit)
	}
}

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }
