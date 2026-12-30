package personal_test

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// HTTP/2 frame types, flags and error codes (RFC 9113, sections 6 and 7).
const (
	h2Data      = 0x0
	h2Headers   = 0x1
	h2RSTStream = 0x3
	h2Settings  = 0x4
	h2GoAway    = 0x7

	h2FlagAck        = 0x1
	h2FlagEndStream  = 0x1
	h2FlagEndHeaders = 0x4

	h2ProtocolError = 0x1
	h2RefusedStream = 0x7
)

func h2Frame(w io.Writer, kind, flags byte, stream uint32, payload []byte) error {
	n := len(payload)
	b := []byte{byte(n >> 16), byte(n >> 8), byte(n), kind, flags}
	b = binary.BigEndian.AppendUint32(b, stream)
	_, err := w.Write(append(b, payload...))

	return err
}

// paymentAnswer is an answer to every payment call.
const paymentAnswer = `{"paymentId":"001","status":"awaiting_confirmation"}`

// h2Refusal is how the server turns a request down after reading all of it.
type h2Refusal func(w io.Writer, stream uint32) (closeConn bool)

func h2Reset(code uint32) h2Refusal {
	return func(w io.Writer, stream uint32) bool {
		_ = h2Frame(w, h2RSTStream, 0, stream, binary.BigEndian.AppendUint32(nil, code))

		return false
	}
}

// h2Leave sends a GOAWAY saying that no stream was processed.
func h2Leave(w io.Writer, _ uint32) bool {
	_ = h2Frame(w, h2GoAway, 0, 0, make([]byte, 8))

	return true
}

// newH2Server starts an HTTP/2 server that refuses the first request and
// answers later ones with paymentAnswer. net/http's own server
// cannot refuse a stream on demand, so the frames are written by hand.
// requests counts the complete requests the server has read.
func newH2Server(t *testing.T, refuse h2Refusal) (srv *httptest.Server, requests *atomic.Int32) {
	t.Helper()
	requests = new(atomic.Int32)
	srv = httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.TLS = &tls.Config{NextProtos: []string{"h2"}}
	srv.Config.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){
		"h2": func(_ *http.Server, conn *tls.Conn, _ http.Handler) {
			defer conn.Close()
			preface := make([]byte, len("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"))
			if _, err := io.ReadFull(conn, preface); err != nil {
				return
			}
			_ = h2Frame(conn, h2Settings, 0, 0, nil)
			for {
				var head [9]byte
				if _, err := io.ReadFull(conn, head[:]); err != nil {
					return
				}
				size := int64(head[0])<<16 | int64(head[1])<<8 | int64(head[2])
				if _, err := io.CopyN(io.Discard, conn, size); err != nil {
					return
				}
				kind, flags := head[3], head[4]
				stream := binary.BigEndian.Uint32(head[5:])
				if kind == h2Settings && flags&h2FlagAck == 0 {
					_ = h2Frame(conn, h2Settings, h2FlagAck, 0, nil)
				}
				if (kind != h2Data && kind != h2Headers) || flags&h2FlagEndStream == 0 {
					continue
				}
				if requests.Add(1) == 1 {
					if refuse(conn, stream) {
						return
					}

					continue
				}
				// 0x88 is ":status: 200" in HPACK's static table.
				_ = h2Frame(conn, h2Headers, h2FlagEndHeaders, stream, []byte{0x88})
				_ = h2Frame(conn, h2Data, h2FlagEndStream, stream, []byte(paymentAnswer))
			}
		},
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	return srv, requests
}

func h2Client(srv *httptest.Server) *personal.Client {
	roots := srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs //nolint:forcetypeassert // httptest documents it
	tr := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: roots}}

	return personal.New("test-token", monobank.WithBaseURL(srv.URL),
		monobank.WithHTTPClient(&http.Client{Transport: tr}),
		monobank.WithUnsafeRetries(true), monobank.WithRetry(3, time.Millisecond, time.Millisecond))
}

// After each of these three refusals the status call reaches the server
// the number of times given in the table; the create call must reach it
// once.
func TestCreatePayment_sentOnceOverHTTP2(t *testing.T) {
	for _, tc := range []struct {
		name           string
		refuse         h2Refusal
		statusRequests int
	}{
		{"REFUSED_STREAM", h2Reset(h2RefusedStream), 2},
		{"PROTOCOL_ERROR", h2Reset(h2ProtocolError), protocolErrorStatusRequests},
		{"GOAWAY", h2Leave, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			srv, requests := newH2Server(t, tc.refuse)
			_, err := h2Client(srv).PaymentStatus(ctx, "001")
			if tc.statusRequests > 1 {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			assert.EqualValues(t, tc.statusRequests, requests.Load(), "requests the server read for the status call")

			srv, requests = newH2Server(t, tc.refuse)
			_, err = h2Client(srv).CreatePayment(ctx, paymentRequest())
			assert.Error(t, err)
			assert.EqualValues(t, 1, requests.Load())
		})
	}
}

// A 5xx reaches the caller after one request, also with every retry the
// client can be given.
func TestCreatePayment_sentOnce(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Equal(t, "/personal/payment/create", r.RequestURI)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := personal.New("test-token", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		monobank.WithUnsafeRetries(true), monobank.WithRetry(3, time.Millisecond, time.Millisecond))

	for _, account := range []string{"", "kKGVoZuHWzqVoZuH"} {
		requests.Store(0)
		req := paymentRequest()
		req.Account = account
		_, err := c.CreatePayment(t.Context(), req)
		assert.Error(t, err)
		assert.EqualValues(t, 1, requests.Load())
	}
}

// net/http repeats a request with an Idempotency-Key when a reused
// connection closes without an answer. A create request must not be
// repeated even then.
func TestCreatePayment_sentOnceOnDroppedConnection(t *testing.T) {
	var (
		mu      sync.Mutex
		warm    string   // address of the connection the status call used
		creates []string // the same for every create request
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/personal/payment/status", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		warm = r.RemoteAddr
		mu.Unlock()
		_, _ = io.WriteString(w, paymentAnswer)
	})
	mux.HandleFunc("/personal/payment/create", func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		creates = append(creates, r.RemoteAddr)
		mu.Unlock()
		panic(http.ErrAbortHandler)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := personal.New("test-token", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		monobank.WithUnsafeRetries(true), monobank.WithRetry(3, time.Millisecond, time.Millisecond),
		monobank.WithRequestHook(func(r *http.Request) { r.Header.Set("Idempotency-Key", "k1") }))

	// A connection returns to the idle pool a moment after its response
	// is read, so under load the create call may open a new one, which
	// net/http never repeats on. Try until it reuses the warm one.
	for range 100 {
		mu.Lock()
		creates = nil
		mu.Unlock()
		_, err := c.PaymentStatus(t.Context(), "001")
		require.NoError(t, err)

		_, err = c.CreatePayment(t.Context(), paymentRequest())
		require.Error(t, err)

		mu.Lock()
		reused, sent := len(creates) > 0 && creates[0] == warm, len(creates)
		mu.Unlock()
		if reused {
			assert.Equal(t, 1, sent)

			return
		}
	}
	t.Fatal("the create call never reused a connection")
}

// A cancel is sent once too: the bank answers 400 to a repeat of a cancel
// that worked. The status call, a read sent as a POST, is retried.
func TestCancelPayment_sentOnce(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	c := personal.New("test-token", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		monobank.WithUnsafeRetries(true), monobank.WithRetry(3, time.Millisecond, time.Millisecond))

	_, err := c.CancelPayment(t.Context(), "p1")
	require.Error(t, err)
	assert.EqualValues(t, 1, requests.Load(), "cancel")

	requests.Store(0)
	_, err = c.PaymentStatus(t.Context(), "p1")
	require.Error(t, err)
	assert.EqualValues(t, 3, requests.Load(), "status")
}
