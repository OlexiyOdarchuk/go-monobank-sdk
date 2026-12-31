package otelmonobank_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/otelmonobank"
	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The names, types and values here are those of the HTTP client span in
// https://opentelemetry.io/docs/specs/semconv/http/http-spans/, written out
// rather than taken from the semconv package, so that a new version of it
// cannot change them unnoticed.

// attrs is every attribute of s. It fails on one that was set twice.
func attrs(t *testing.T, s *recordedSpan) map[string]any {
	t.Helper()
	out := map[string]any{}
	for _, kv := range s.attrs {
		assert.NotContains(t, out, string(kv.Key), "set twice")
		out[string(kv.Key)] = kv.Value.AsInterface()
	}

	return out
}

// statement is a path with values of the request, and what a span has of it.
const (
	statementPath     = "/personal/statement/" + accID + "/1700000000/1700086400?x=" + queryMark
	statementTemplate = "/personal/statement/{account}/{from}/{to}"
	statementRedacted = "/personal/statement/REDACTED/REDACTED/REDACTED"
)

// traced sends one GET of statementPath and returns its spans, which have
// ended and hold no value of the request.
//
//nolint:revive // t first, as in the other helpers
func traced(t *testing.T, ctx context.Context, opts ...monobank.Option) ([]*recordedSpan, error) {
	t.Helper()
	tr := &recordingTracer{}
	c := monobank.New(append(opts, otelmonobank.WithTracer(tr))...)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, statementPath, http.NoBody)
	require.NoError(t, err)
	err = c.Do(req, nil)
	spans := tr.recorded()
	for _, s := range spans {
		assert.True(t, s.ended)
		assert.Equal(t, trace.SpanKindClient, s.kind)
		assert.Equal(t, "GET "+statementTemplate, s.name)
		assertNoIdentifiers(t, s)
	}

	return spans, err
}

// sent is what every span of traced has, for a server at base.
func sent(t *testing.T, base string) map[string]any {
	t.Helper()
	u, err := url.Parse(base)
	require.NoError(t, err)
	port, err := strconv.ParseInt(u.Port(), 10, 64)
	require.NoError(t, err)

	return map[string]any{
		"http.request.method": "GET",
		"server.address":      "127.0.0.1",
		"server.port":         port,
		"url.full":            base + statementRedacted,
		"url.template":        statementTemplate,
	}
}

func with(m map[string]any, kv ...any) map[string]any {
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}

	return m
}

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	return srv
}

func TestAttributes_success(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) })
	spans, err := traced(t, t.Context(), monobank.WithBaseURL(srv.URL))
	require.NoError(t, err)
	require.Len(t, spans, 1)
	assert.Equal(t, with(sent(t, srv.URL), "http.response.status_code", int64(200)), attrs(t, spans[0]))
	assert.Equal(t, codes.Unset, spans[0].status.code)
}

// The status code says the reason, so the status has no description.
func TestAttributes_errorStatus(t *testing.T) {
	for _, status := range []int{400, 404, 429, 501} {
		srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		spans, err := traced(t, t.Context(), monobank.WithBaseURL(srv.URL), monobank.WithRetry(1, 0, 0))
		require.Error(t, err)
		require.Len(t, spans, 1)
		assert.Equal(t, with(sent(t, srv.URL),
			"http.response.status_code", int64(status), "error.type", strconv.Itoa(status)), attrs(t, spans[0]))
		assert.Equal(t, codes.Error, spans[0].status.code)
		assert.Empty(t, spans[0].status.desc)
		assert.NoError(t, spans[0].err)
	}
}

// Only a repeated span has the count, and it starts from 1.
func TestAttributes_retry(t *testing.T) {
	n := 0
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		n++
		if n < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}
		_, _ = io.WriteString(w, `{}`)
	})
	spans, err := traced(t, t.Context(), monobank.WithBaseURL(srv.URL), monobank.WithRetry(3, time.Millisecond, time.Millisecond))
	require.NoError(t, err)
	require.Len(t, spans, 3)
	assert.Equal(t, with(sent(t, srv.URL),
		"http.response.status_code", int64(503), "error.type", "503"), attrs(t, spans[0]))
	assert.Equal(t, with(sent(t, srv.URL), "http.request.resend_count", int64(1),
		"http.response.status_code", int64(503), "error.type", "503"), attrs(t, spans[1]))
	assert.Equal(t, with(sent(t, srv.URL), "http.request.resend_count", int64(2),
		"http.response.status_code", int64(200)), attrs(t, spans[2]))
}

// Attempts without an answer are counted too.
func TestAttributes_retryAfterFailedConnection(t *testing.T) {
	base := closedPort(t)
	spans, err := traced(t, t.Context(), monobank.WithBaseURL(base), monobank.WithRetry(2, time.Millisecond, time.Millisecond))
	require.Error(t, err)
	require.Len(t, spans, 2)
	assert.Equal(t, with(sent(t, base), "error.type", "connection_error"), attrs(t, spans[0]))
	assert.Equal(t, with(sent(t, base), "error.type", "connection_error", "http.request.resend_count", int64(1)), attrs(t, spans[1]))
}

// The refusal is in the body, which the span does not know of.
func TestAttributes_refusalInA200(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"errCode":"X","errText":"y"}`)
	})
	spans, err := traced(t, t.Context(), monobank.WithBaseURL(srv.URL))
	var refused *monobank.APIError
	require.ErrorAs(t, err, &refused)
	require.Len(t, spans, 1)
	assert.Equal(t, with(sent(t, srv.URL), "http.response.status_code", int64(200)), attrs(t, spans[0]))
	assert.Equal(t, codes.Unset, spans[0].status.code)
}

func closedPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, l.Close())

	return "http://" + l.Addr().String()
}

func TestAttributes_failedConnection(t *testing.T) {
	base := closedPort(t)
	spans, err := traced(t, t.Context(), monobank.WithBaseURL(base), monobank.WithRetry(1, 0, 0))
	require.Error(t, err)
	require.Len(t, spans, 1)
	assert.Equal(t, with(sent(t, base), "error.type", "connection_error"), attrs(t, spans[0]))
	assert.Equal(t, codes.Error, spans[0].status.code)
	assert.Error(t, spans[0].err)
}

// hanging answers only when the client has gone.
func hanging(t *testing.T) *httptest.Server {
	t.Helper()

	return serve(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
}

func TestAttributes_timeout(t *testing.T) {
	srv := hanging(t)
	short, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	past, cancelPast := context.WithDeadline(t.Context(), time.Unix(1, 0))
	defer cancelPast()
	for name, tc := range map[string]struct {
		ctx    context.Context
		client *http.Client
	}{
		"of the client":  {t.Context(), &http.Client{Timeout: 50 * time.Millisecond}},
		"of the context": {short, &http.Client{}},
		"before the send": {past, &http.Client{}},
			c, stop := context.WithDeadline(t.Context(), time.Unix(1, 0))
			stop()
			return c
		}(), &http.Client{}},
	} {
		t.Run(name, func(t *testing.T) {
			spans, err := traced(t, tc.ctx, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(tc.client), monobank.WithRetry(1, 0, 0))
			require.Error(t, err)
			require.Len(t, spans, 1)
			assert.Equal(t, with(sent(t, srv.URL), "error.type", "timeout"), attrs(t, spans[0]))
			assert.Equal(t, codes.Error, spans[0].status.code)
		})
	}
}

// The convention does not treat a cancellation by the caller as an error.
func TestAttributes_cancelledByTheCaller(t *testing.T) {
	for name, cause := range map[string]error{"without a cause": nil, "with a cause": errors.New("the user left")} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			srv := serve(t, func(_ http.ResponseWriter, r *http.Request) {
				cancel(cause)
				<-r.Context().Done()
			})
			spans, err := traced(t, ctx, monobank.WithBaseURL(srv.URL))
			require.Error(t, err)
			require.Len(t, spans, 1)
			assert.Equal(t, sent(t, srv.URL), attrs(t, spans[0]))
			assert.Equal(t, codes.Unset, spans[0].status.code)
			assert.NoError(t, spans[0].err)
		})
	}
}

// A cancellation that is not the caller's is an error like any other, and so
// is another failure when the caller has cancelled.
func TestAttributes_otherCancellation(t *testing.T) {
	spans, err := traced(t, t.Context(), monobank.WithHTTPDoer(failing(context.Canceled)), monobank.WithRetry(1, 0, 0))
	require.Error(t, err)
	require.Len(t, spans, 1)
	assert.Equal(t, "_OTHER", attrs(t, spans[0])["error.type"])
	assert.Equal(t, codes.Error, spans[0].status.code)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	spans, err = traced(t, ctx, monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
		cancel()

		return nil, io.ErrUnexpectedEOF
	})))
	require.Error(t, err)
	require.Len(t, spans, 1)
	assert.Equal(t, "connection_error", attrs(t, spans[0])["error.type"])
	assert.Equal(t, codes.Error, spans[0].status.code)
}

func failing(err error) doerFunc {
	return func(*http.Request) (*http.Response, error) { return nil, err }
}

// markedError names its own type, as the semconv helper would take it.
type markedError struct{}

func (markedError) Error() string     { return "x" }
func (markedError) ErrorType() string { return "acc-MARK-1" }

// The values of error.type are the ones the godoc lists, and no text of the
// error is among them.
func TestAttributes_errorType(t *testing.T) {
	var nilURLError *url.Error
	for _, tc := range []struct {
		name, want string
		err        error
	}{
		{"unknown host", "dns_error", &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "h", IsNotFound: true}}},
		{"slow resolver", "timeout", &net.OpError{Op: "dial", Err: &net.DNSError{Err: "i/o timeout", IsTimeout: true}}},
		{"alert of the server", "tls_error", &net.OpError{Op: "remote error", Err: errors.New("tls: bad certificate")}},
		{"reset", "connection_error", &net.OpError{Op: "read", Err: errors.New("connection reset by peer")}},
		{"closed before the answer", "connection_error", io.EOF},
		{"wrapped", "dns_error", fmt.Errorf("proxy: %w", &net.DNSError{Err: "no such host"})},
		{"unknown", "_OTHER", errors.New(accID)},
		{"names itself", "_OTHER", markedError{}},
		{"panics", "_OTHER", nilURLError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err != error(nilURLError) {
				tc.err = &url.Error{Op: "Get", URL: "http://h" + statementPath, Err: tc.err}
			}
			spans, err := traced(t, t.Context(), monobank.WithHTTPDoer(failing(tc.err)), monobank.WithRetry(1, 0, 0))
			require.Error(t, err)
			require.Len(t, spans, 1)
			assert.Equal(t, tc.want, attrs(t, spans[0])["error.type"])
		})
	}
}

func TestAttributes_untrustedCertificate(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the handshake fails on purpose
	srv.StartTLS()
	defer srv.Close()
	spans, err := traced(t, t.Context(), monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(&http.Client{}), monobank.WithRetry(1, 0, 0))
	require.Error(t, err)
	require.Len(t, spans, 1)
	assert.Equal(t, with(sent(t, srv.URL), "error.type", "tls_error"), attrs(t, spans[0]))
}

// The address and the port are those of the base URL, or the default port of
// its scheme; its path is in front of the route. An identifier in it is
// replaced as well.
func TestAttributes_baseURL(t *testing.T) {
	ok := doerFunc(func(r *http.Request) (*http.Response, error) { return okResponse(r), nil })
	for _, tc := range []struct {
		base, address string
		port          int64
		full, tmpl    string
	}{
		{"https://proxy.example:8443/mono", "proxy.example", 8443, "https://proxy.example:8443/mono", "/mono"},
		{"https://proxy.example/Tenant42/mono/", "proxy.example", 443, "https://proxy.example/REDACTED/mono", "/{id}/mono"},
		{"https://api.monobank.ua", "api.monobank.ua", 443, "https://api.monobank.ua", ""},
		{"http://localhost", "localhost", 80, "http://localhost", ""},
		{"http://[::1]:9000", "::1", 9000, "http://[::1]:9000", ""},
	} {
		t.Run(tc.base, func(t *testing.T) {
			tr := &recordingTracer{}
			c := monobank.New(monobank.WithBaseURL(tc.base), monobank.WithHTTPDoer(ok), otelmonobank.WithTracer(tr))
			req, _ := http.NewRequest(http.MethodGet, statementPath, http.NoBody)
			require.NoError(t, c.Do(req, nil))
			spans := tr.recorded()
			require.Len(t, spans, 1)
			assert.Equal(t, "GET "+tc.tmpl+statementTemplate, spans[0].name)
			assert.Equal(t, map[string]any{
				"http.request.method":       "GET",
				"server.address":            tc.address,
				"server.port":               tc.port,
				"url.full":                  tc.full + statementRedacted,
				"url.template":              tc.tmpl + statementTemplate,
				"http.response.status_code": int64(200),
			}, attrs(t, spans[0]))
			_, err := url.Parse(attr(spans[0], "url.full"))
			assert.NoError(t, err)
			assertNoIdentifiers(t, spans[0])
		})
	}
}

// The convention takes the address from the Host header, which a hook may set.
func TestAttributes_hostHeader(t *testing.T) {
	spans, err := traced(t, t.Context(),
		monobank.WithBaseURL("http://127.0.0.1:9000"),
		monobank.WithRequestHook(func(r *http.Request) { r.Host = "api.example:8443" }),
		monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) { return okResponse(r), nil })))
	require.NoError(t, err)
	require.Len(t, spans, 1)
	got := attrs(t, spans[0])
	assert.Equal(t, "api.example", got["server.address"])
	assert.Equal(t, int64(8443), got["server.port"])
	assert.Equal(t, "http://127.0.0.1:9000"+statementRedacted, got["url.full"])
}

// The names of methods are case-sensitive; one that the convention does not
// list is _OTHER, and HTTP in the name of the span.
func TestAttributes_method(t *testing.T) {
	for _, tc := range []struct {
		method, want, name string
		original           any
	}{
		{"", "GET", "GET /x", nil}, // net/http sends it as GET
		{"GET", "GET", "GET /x", nil},
		{"HEAD", "HEAD", "HEAD /x", nil},
		{"POST", "POST", "POST /x", nil},
		{"PUT", "PUT", "PUT /x", nil},
		{"PATCH", "PATCH", "PATCH /x", nil},
		{"DELETE", "DELETE", "DELETE /x", nil},
		{"CONNECT", "CONNECT", "CONNECT /x", nil},
		{"OPTIONS", "OPTIONS", "OPTIONS /x", nil},
		{"TRACE", "TRACE", "TRACE /x", nil},
		{"QUERY", "QUERY", "QUERY /x", nil},
		{"get", "_OTHER", "HTTP /x", "get"},
		{"PURGE", "_OTHER", "HTTP /x", "PURGE"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			tr := &recordingTracer{}
			c := monobank.New(otelmonobank.WithTracer(tr), monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
				return okResponse(r), nil
			})))
			req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
			req.Method = tc.method
			require.NoError(t, c.Do(req, nil))
			spans := tr.recorded()
			require.Len(t, spans, 1)
			assert.Equal(t, tc.name, spans[0].name)
			got := attrs(t, spans[0])
			assert.Equal(t, tc.want, got["http.request.method"])
			assert.Equal(t, tc.original, got["http.request.method_original"])
		})
	}
}

// None of the names of otelmonobank/v1.0.2 is left.
func TestAttributes_noOldNames(t *testing.T) {
	spans, _ := traced(t, t.Context(), monobank.WithBaseURL(closedPort(t)), monobank.WithRetry(1, 0, 0))
	require.Len(t, spans, 1)
	for name := range attrs(t, spans[0]) {
		assert.False(t, strings.HasPrefix(name, "http.") && strings.Count(name, ".") == 1, name)
	}
}
