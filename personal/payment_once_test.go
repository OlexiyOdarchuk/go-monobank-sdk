package personal_test

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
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
// answers later ones with an empty JSON object. net/http's own server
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
				_ = h2Frame(conn, h2Data, h2FlagEndStream, stream, []byte("{}"))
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

// net/http repeats an HTTP/2 request by itself after these three
// refusals. The status call shows that it does so here; the create call
// must reach the server once.
func TestCreatePayment_sentOnceOverHTTP2(t *testing.T) {
	for name, refuse := range map[string]h2Refusal{
		"REFUSED_STREAM": h2Reset(h2RefusedStream),
		"PROTOCOL_ERROR": h2Reset(h2ProtocolError),
		"GOAWAY":         h2Leave,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			srv, requests := newH2Server(t, refuse)
			_, err := h2Client(srv).PaymentStatus(ctx, "001")
			require.NoError(t, err)
			assert.EqualValues(t, 2, requests.Load(), "an unmarked request is repeated by net/http")

			srv, requests = newH2Server(t, refuse)
			_, err = h2Client(srv).CreatePayment(ctx, paymentRequest())
			assert.Error(t, err)
			assert.EqualValues(t, 1, requests.Load())
		})
	}
}

// A 5xx and a connection closed without an answer reach the caller after
// one request, also with every retry the client can be given.
func TestCreatePayment_sentOnce(t *testing.T) {
	for name, fail := range map[string]http.HandlerFunc{
		"503": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		},
		"dropped connection": func(http.ResponseWriter, *http.Request) {
			panic(http.ErrAbortHandler)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				requests.Add(1)
				fail(w, r)
			}))
			defer srv.Close()
			c := personal.New("test-token", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
				monobank.WithUnsafeRetries(true), monobank.WithRetry(3, time.Millisecond, time.Millisecond))

			_, err := c.CreatePayment(t.Context(), paymentRequest())

			assert.Error(t, err)
			assert.EqualValues(t, 1, requests.Load())
		})
	}
}
