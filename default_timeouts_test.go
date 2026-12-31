package monobank_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
)

// replaceDefaultTransport puts tr in place of http.DefaultTransport.
func replaceDefaultTransport(t *testing.T, tr http.RoundTripper) {
	t.Helper()
	was := http.DefaultTransport
	http.DefaultTransport = tr
	t.Cleanup(func() { http.DefaultTransport = was })
}

const plain = "http://127.0.0.1"

// ownClients calls each client that the SDK gives an HTTP client of its own,
// once and without retries.
func ownClients(t *testing.T) map[string]func(context.Context) error {
	t.Helper()
	b := bank.New(monobank.WithBaseURL(plain), monobank.WithRetry(1, 0, 0))
	j, err := jar.New(jar.WithAPIBaseURL(plain), jar.WithSendBaseURL(plain), jar.WithRetry(1, 0, 0))
	require.NoError(t, err)
	i, err := installment.New("store", "secret", installment.WithBaseURL(plain), installment.WithRetry(1, 0, 0))
	require.NoError(t, err)
	cert, key := certificate(t)
	mtls, err := openbanking.NewMTLSHTTPClient(openbanking.MTLSConfig{CertPEM: cert, KeyPEM: key})
	require.NoError(t, err)
	o := openbanking.New(monobank.WithBaseURL(plain), monobank.WithRetry(1, 0, 0), monobank.WithHTTPClient(mtls))

	return map[string]func(context.Context) error{
		"bank": func(ctx context.Context) error { return fails(b.Rates(ctx)) },
		"jar":  func(ctx context.Context) error { return fails(j.ByLongID(ctx, "abc")) },
		"installment": func(ctx context.Context) error {
			return fails(i.OrderState(ctx, "3f1b2c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"))
		},
		"openbanking": func(ctx context.Context) error {
			return fails(o.Accounts(ctx, openbanking.AccountsOptions{AccountOptions: openbanking.AccountOptions{ConsentID: "c1"}}))
		},
	}
}

func certificate(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

// Every client that the SDK builds itself gives up connecting after 10 s and
// the whole request after 60 s.
func TestDefaultTimeouts(t *testing.T) {
	silent := func(context.Context, string, string) (net.Conn, error) {
		here, there := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, there) }()

		return here, nil
	}
	hangs := func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()

		return nil, ctx.Err()
	}
	for name, tt := range map[string]struct {
		dial func(context.Context, string, string) (net.Conn, error)
		want time.Duration
	}{"connect": {hangs, 10 * time.Second}, "answer": {silent, 60 * time.Second}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				replaceDefaultTransport(t, &http.Transport{DialContext: tt.dial})
				for name, call := range ownClients(t) {
					start := time.Now()
					err := call(t.Context())
					var timeout net.Error
					require.ErrorAs(t, err, &timeout, name)
					assert.True(t, timeout.Timeout(), name)
					assert.Equal(t, tt.want, time.Since(start), name)
				}
			})
		})
	}
}

// A client or a transport of the caller's keeps its own limits.
func TestDefaultTimeouts_callersOwn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			time.Sleep(2 * time.Minute)

			return nil, errors.New("slow")
		}}
		for want, opt := range map[time.Duration]monobank.Option{
			90 * time.Second: monobank.WithHTTPClient(&http.Client{Transport: tr, Timeout: 90 * time.Second}),
			60 * time.Second: monobank.WithRoundTripper(tr),
		} {
			start := time.Now()
			require.Error(t, fails(bank.New(monobank.WithRetry(1, 0, 0), opt).Rates(t.Context())))
			assert.Equal(t, want, time.Since(start))
		}
		time.Sleep(2 * time.Minute) // net/http lets a dial go on after the request
	})
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A program or a test that replaces http.DefaultTransport gets the requests of
// a client that was built before.
func TestDefaultClient_followsDefaultTransport(t *testing.T) {
	c := bank.New()
	replaceDefaultTransport(t, roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewBufferString("[]")), Request: r}, nil
	}))
	_, err := c.Rates(t.Context())
	require.NoError(t, err)
}
