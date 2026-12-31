package openbanking

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// pemCertificate is the PEM block type of an X.509 certificate.
const pemCertificate = "CERTIFICATE"

// mtlsBank is a fake bank that, like the real one, refuses a handshake
// without a client certificate it trusts. It returns the server and
// the PEM of its own certificate, for MTLSConfig.RootCAsPEM.
func mtlsBank(t *testing.T, clientCertPEM []byte, seenCN *atomic.Value) (srv *httptest.Server, caPEM []byte) {
	t.Helper()
	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(clientCertPEM))

	srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
			seenCN.Store(r.TLS.PeerCertificates[0].Subject.CommonName)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"consentStatus":"valid"}`)
	}))
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	return srv, pem.EncodeToMemory(&pem.Block{Type: pemCertificate, Bytes: srv.Certificate().Raw})
}

func TestNewMTLS_presentsCertificate(t *testing.T) {
	certPEM, keyPEM := selfSignedPEM(t)
	var seenCN atomic.Value
	srv, caPEM := mtlsBank(t, certPEM, &seenCN)

	var hooked atomic.Bool
	cli, err := NewMTLS(
		MTLSConfig{CertPEM: certPEM, KeyPEM: keyPEM, RootCAsPEM: caPEM},
		monobank.WithBaseURL(srv.URL),
		// An option after the certificate that does not touch the
		// transport keeps it.
		monobank.WithRequestHook(func(*http.Request) { hooked.Store(true) }),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })

	st, err := cli.ConsentStatus(context.Background(), "c1")
	require.NoError(t, err)
	assert.Equal(t, ConsentValid, st.ConsentStatus)
	assert.Equal(t, "openbanking-test", seenCN.Load())
	assert.True(t, hooked.Load())
}

// The same server refuses a client built by New without a certificate:
// the failure NewMTLS moves from the first call to the constructor.
func TestNew_withoutCertificateFailsHandshake(t *testing.T) {
	certPEM, _ := selfSignedPEM(t)
	var seenCN atomic.Value
	srv, caPEM := mtlsBank(t, certPEM, &seenCN)

	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(caPEM))
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	cli := New(monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(&http.Client{Transport: tr}),
		monobank.WithRetry(3, time.Millisecond, time.Millisecond))
	t.Cleanup(func() { _ = cli.Close() })

	_, err := cli.ConsentStatus(context.Background(), "c1")
	require.Error(t, err)
	var apiErr *monobank.APIError
	assert.NotErrorAs(t, err, &apiErr, "a refused handshake is a transport error, not an HTTP status")
	assert.Nil(t, seenCN.Load())
}

func TestNewMTLS_rejectsConfigBeforeAnyCall(t *testing.T) {
	certPEM, keyPEM := selfSignedPEM(t)
	for name, tc := range map[string]struct {
		cfg  MTLSConfig
		want error
	}{
		"no certificate": {MTLSConfig{KeyPEM: keyPEM}, ErrNoClientCert},
		"no key":         {MTLSConfig{CertPEM: certPEM}, ErrNoClientCert},
		"empty":          {MTLSConfig{}, ErrNoClientCert},
		"bad CA":         {MTLSConfig{CertPEM: certPEM, KeyPEM: keyPEM, RootCAsPEM: []byte("x")}, ErrInvalidCA},
	} {
		t.Run(name, func(t *testing.T) {
			cli, err := NewMTLS(tc.cfg)
			require.ErrorIs(t, err, tc.want)
			assert.Nil(t, cli)
		})
	}

	_, err := NewMTLS(MTLSConfig{CertPEM: certPEM, KeyPEM: []byte("not a key")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "load client certificate")
}
