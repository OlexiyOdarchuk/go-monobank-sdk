package acquiring_test

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

const (
	processingAnswer = `{"invoiceId":"p2_x","status":"processing","amount":4200,"ccy":980}`
	pollInterval     = 2 * time.Second
)

// reply is what the fake bank does with one status request.
type reply struct {
	status     int // 0 means 200
	body       string
	retryAfter string
	err        error
}

// pollClient gives the replies in turn, the last one for ever, and notes
// when each request came. One attempt per call, so that the poll sees each
// failure.
func pollClient(replies ...reply) (*acquiring.Client, *[]time.Time) {
	var at []time.Time
	cli := acquiring.New("tok", monobank.WithRetry(1, 0, 0),
		monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
			r := replies[min(len(at), len(replies)-1)]
			at = append(at, time.Now())
			if r.err != nil {
				return nil, r.err
			}
			h := http.Header{}
			if r.retryAfter != "" {
				h.Set("Retry-After", r.retryAfter)
			}

			return &http.Response{StatusCode: max(r.status, http.StatusOK), Header: h, Body: io.NopCloser(strings.NewReader(r.body))}, nil
		})))

	return cli, &at
}

func TestPollInvoice_goesOnAfterATemporaryFailure(t *testing.T) {
	for name, failure := range map[string]reply{
		"408": {status: 408}, "429": {status: 429}, "500": {status: 500}, "503": {status: 503}, "599": {status: 599},
		"TMR with another status": {status: 400, body: `{"errCode":"TMR"}`},
		"dropped connection":      {err: io.ErrUnexpectedEOF},
		"request timeout":         {err: context.DeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cli, at := pollClient(reply{body: processingAnswer}, failure, failure, reply{body: invoiceAnswer})
				inv, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Interval: pollInterval, Timeout: time.Minute})
				require.NoError(t, err)
				assert.Equal(t, acquiring.InvoiceSuccess, inv.Status)
				require.Len(t, *at, 4)
				for i := 1; i < 4; i++ {
					assert.Equal(t, pollInterval, (*at)[i].Sub((*at)[i-1]))
				}
			})
		})
	}
}

func TestPollInvoice_waitsForRetryAfter(t *testing.T) {
	for hint, want := range map[string]time.Duration{"45": 45 * time.Second, "1": pollInterval} {
		synctest.Test(t, func(t *testing.T) {
			cli, at := pollClient(reply{status: 429, retryAfter: hint}, reply{body: invoiceAnswer})
			_, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Interval: pollInterval, Timeout: time.Minute})
			require.NoError(t, err)
			require.Len(t, *at, 2)
			assert.Equal(t, want, (*at)[1].Sub((*at)[0]))
		})
	}
}

// Waiting for a pause that ends after the deadline would only delay the
// same answer.
func TestPollInvoice_retryAfterPastDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cli, at := pollClient(reply{body: processingAnswer}, reply{status: 429, retryAfter: "60"})
		start := time.Now()
		inv, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Interval: pollInterval, Timeout: 30 * time.Second})
		require.ErrorIs(t, err, acquiring.ErrPollTimeout)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorIs(t, err, monobank.ErrTooManyRequests)
		require.NotNil(t, inv)
		assert.Equal(t, acquiring.InvoiceProcessing, inv.Status)
		assert.Len(t, *at, 2)
		assert.Equal(t, pollInterval, time.Since(start))
	})
}

// The context bounds the wait, and the error says what the bank answered
// last.
func TestPollInvoice_failureUntilTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		cli, _ := pollClient(reply{body: processingAnswer}, reply{status: 503})
		inv, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Interval: pollInterval, Timeout: 11 * time.Second})
		require.ErrorIs(t, err, acquiring.ErrPollTimeout)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		var apiErr *monobank.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, 503, apiErr.StatusCode)
		require.NotNil(t, inv)
		assert.Equal(t, acquiring.InvoiceProcessing, inv.Status)
		assert.LessOrEqual(t, time.Since(start), 11*time.Second)
	})
	// A failure that is over is not the reason of the timeout.
	synctest.Test(t, func(t *testing.T) {
		cli, _ := pollClient(reply{status: 503}, reply{body: processingAnswer})
		_, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Interval: pollInterval, Timeout: 11 * time.Second})
		require.ErrorIs(t, err, acquiring.ErrPollTimeout)
		var apiErr *monobank.APIError
		assert.False(t, errors.As(err, &apiErr))
	})
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(5*time.Second, cancel)
		cli, _ := pollClient(reply{body: processingAnswer}, reply{status: 503})
		inv, err := cli.PollInvoice(ctx, "p2_x", acquiring.PollOptions{Interval: pollInterval})
		require.ErrorIs(t, err, context.Canceled)
		require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
		require.NotNil(t, inv)
	})
}

// Waiting does not help here, but the last status is not lost.
func TestPollInvoice_failureThatEndsIt(t *testing.T) {
	for name, failure := range map[string]reply{
		"400": {status: 400}, "403": {status: 403}, "404": {status: 404}, "409": {status: 409},
		"not JSON": {body: `<html>`}, "no status": {body: `{"invoiceId":"p2_x","amount":1,"ccy":980}`}, "empty": {},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cli, at := pollClient(reply{body: processingAnswer}, failure)
				inv, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Interval: pollInterval, Timeout: time.Minute})
				require.Error(t, err)
				require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
				require.NotNil(t, inv)
				assert.Equal(t, acquiring.InvoiceProcessing, inv.Status)
				assert.Len(t, *at, 2)
			})
		})
	}
	// An answer with a bad refund entry still says what the state is.
	synctest.Test(t, func(t *testing.T) {
		cli, _ := pollClient(reply{body: processingAnswer},
			reply{body: `{"invoiceId":"p2_x","status":"reversed","amount":1,"ccy":980,"cancelList":[{}]}`})
		inv, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Interval: pollInterval, Timeout: time.Minute})
		require.ErrorContains(t, err, "cancelList[0]")
		require.NotNil(t, inv)
		assert.Equal(t, acquiring.InvoiceReversed, inv.Status)
	})
}

// A request the client itself refused will be refused again.
func TestPollInvoice_localFailureEndsIt(t *testing.T) {
	cli := acquiring.New("tok", monobank.WithUserAgentPrefix(""))
	_, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Timeout: time.Minute})
	require.ErrorIs(t, err, monobank.ErrInvalidUserAgent)
	require.NotErrorIs(t, err, acquiring.ErrPollTimeout)

	synctest.Test(t, func(t *testing.T) {
		cli := acquiring.New("tok", monobank.WithMaxResponseSize(5), monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(processingAnswer))}, nil
		})))
		_, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Timeout: time.Minute})
		require.ErrorIs(t, err, monobank.ErrResponseTooLarge)
		require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
	})
}

// Neither will the other side speak TLS, or a version of it that both know.
func TestPollInvoice_noCommonTLSEndsIt(t *testing.T) {
	t.Parallel()
	server := func(t *testing.T, conf *tls.Config) (*httptest.Server, *atomic.Int32) {
		t.Helper()
		var conns atomic.Int32
		srv := httptest.NewUnstartedServer(http.NotFoundHandler())
		srv.Config.ErrorLog = log.New(io.Discard, "", 0)
		srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
			if s == http.StateNew {
				conns.Add(1)
			}
		}
		if srv.TLS = conf; conf != nil {
			srv.StartTLS()
		} else {
			srv.Start()
		}
		t.Cleanup(srv.Close)

		return srv, &conns
	}
	poll := func(t *testing.T, url string, conf *tls.Config, timeout time.Duration) error {
		t.Helper()
		hc := &http.Client{Transport: &http.Transport{TLSClientConfig: conf}}
		_, err := acquiring.New("tok", monobank.WithBaseURL(url), monobank.WithHTTPClient(hc), monobank.WithRetry(1, 1, 1)).
			PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Timeout: timeout, Interval: 500 * time.Millisecond})

		return err
	}
	t.Run("plain HTTP", func(t *testing.T) {
		t.Parallel()
		srv, conns := server(t, nil)
		err := poll(t, "https"+strings.TrimPrefix(srv.URL, "http"), nil, time.Minute)
		require.ErrorIs(t, err, http.ErrSchemeMismatch)
		require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
		assert.EqualValues(t, 1, conns.Load())
	})
	t.Run("not HTTP either", func(t *testing.T) {
		t.Parallel()
		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			for {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				_, _ = conn.Read(make([]byte, 1024))
				_, _ = io.WriteString(conn, "220 mail.example ESMTP\r\n")
				_ = conn.Close()
			}
		}()
		err = poll(t, "https://"+l.Addr().String(), nil, time.Minute)
		var record tls.RecordHeaderError
		require.ErrorAs(t, err, &record)
		require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
	})
	for name, tc := range map[string]struct{ server, client *tls.Config }{
		"the server's is newer": {&tls.Config{MinVersion: tls.VersionTLS13}, &tls.Config{MaxVersion: tls.VersionTLS12}},   //nolint:gosec // the versions are the test
		"the server's is older": {&tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11}, &tls.Config{}}, //nolint:gosec // as above
		"the client has none":   {&tls.Config{}, &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS12}}, //nolint:gosec // as above
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv, conns := server(t, tc.server)
			err := poll(t, srv.URL, tc.client, time.Minute)
			require.Error(t, err)
			require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
			// A client without a version hangs up before it sends anything, so the
			// server may see the connection only after the call has ended.
			assert.Eventually(t, func() bool { return conns.Load() > 0 }, 10*time.Second, time.Millisecond)
			assert.EqualValues(t, 1, conns.Load())
		})
	}
	// Another alert may pass: the server's certificate is being replaced.
	t.Run("another alert", func(t *testing.T) {
		t.Parallel()
		srv, conns := server(t, &tls.Config{GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return nil, errors.New("not now") }}) //nolint:gosec // a test server
		srv.TLS.Certificates = nil
		err := poll(t, srv.URL, nil, 2*time.Second)
		require.ErrorIs(t, err, acquiring.ErrPollTimeout)
		assert.Greater(t, conns.Load(), int32(1))
	})
}

// A server that selects a version the client did not offer.
func TestPollInvoice_unofferedTLSVersionEndsIt(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Read(make([]byte, 4096))
			// A ServerHello (RFC 5246, 7.4.1.3) of TLS 1.1 without a session or extensions.
			hello := append([]byte{22, 3, 2, 0, 42, 2, 0, 0, 38, 3, 2}, make([]byte, 32)...)
			_, _ = conn.Write(append(hello, 0, 0xc0, 0x13, 0))
			_, _ = conn.Read(make([]byte, 64))
			_ = conn.Close()
		}
	}()
	_, err = acquiring.New("tok", monobank.WithBaseURL("https://"+l.Addr().String()), monobank.WithRetry(1, 1, 1)).
		PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Timeout: 5 * time.Second})
	require.ErrorContains(t, err, "protocol version")
	require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
}

// A certificate that does not verify now will not verify after a pause.
func TestPollInvoice_badCertificateEndsIt(t *testing.T) {
	t.Parallel()
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)

	_, err := acquiring.New("tok", monobank.WithBaseURL(srv.URL)).
		PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Timeout: time.Minute})
	var bad *tls.CertificateVerificationError
	require.ErrorAs(t, err, &bad)
	require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
}
