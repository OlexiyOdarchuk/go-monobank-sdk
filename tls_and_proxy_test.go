package monobank_test

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// tlsServer is a local server whose certificate is for host until notAfter,
// and the pool with that certificate.
func tlsServer(t *testing.T, host string, notAfter time.Time, h http.HandlerFunc) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: notAfter.Add(-2 * time.Hour), NotAfter: notAfter,
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the refused handshakes
	srv.StartTLS()
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(cert)

	return srv, pool
}

// The error says why a certificate was refused, in its text and as the type of
// crypto/x509, and the server got no request.
func TestTLS_refusedCertificate(t *testing.T) {
	for name, tt := range map[string]struct {
		host     string
		notAfter time.Time
		trusted  bool
		text     string
		check    func(t *testing.T, err error)
	}{
		"unknown authority": {"127.0.0.1", time.Now().Add(time.Hour), false, "unknown authority", func(t *testing.T, err error) {
			t.Helper()
			var cause x509.UnknownAuthorityError
			require.ErrorAs(t, err, &cause)
		}},
		"expired": {"127.0.0.1", time.Now().Add(-time.Hour), true, "expired", func(t *testing.T, err error) {
			t.Helper()
			var cause x509.CertificateInvalidError
			require.ErrorAs(t, err, &cause)
			assert.Equal(t, x509.Expired, cause.Reason)
		}},
		"wrong host": {"bank.example", time.Now().Add(time.Hour), true, "127.0.0.1", func(t *testing.T, err error) {
			t.Helper()
			var cause x509.HostnameError
			require.ErrorAs(t, err, &cause)
			assert.Equal(t, "127.0.0.1", cause.Host)
		}},
	} {
		srv, pool := tlsServer(t, tt.host, tt.notAfter, func(http.ResponseWriter, *http.Request) { t.Error("a request came") })
		conf := &tls.Config{RootCAs: pool}
		if !tt.trusted {
			conf.RootCAs = x509.NewCertPool()
		}
		for api, call := range apis {
			t.Run(name+"/"+api, func(t *testing.T) {
				err := call(t, srv.URL, &http.Client{Transport: &http.Transport{TLSClientConfig: conf}})
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.text)
				var refused *tls.CertificateVerificationError
				require.ErrorAs(t, err, &refused)
				tt.check(t, err)
				assert.True(t, monobank.NotSent(err))
			})
		}
	}
}

// socksServer is a SOCKS5 proxy (RFC 1928) without authentication that connects
// every request to the address to, and gives the names it was asked for.
func socksServer(t *testing.T, to string) (addr string, asked func() []string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	var (
		mu    sync.Mutex
		names []string
	)
	serve := func(c net.Conn) {
		defer func() { _ = c.Close() }()
		r := bufio.NewReader(c)
		read := func(n int) []byte {
			b := make([]byte, n)
			_, _ = io.ReadFull(r, b)

			return b
		}
		read(int(read(2)[1])) // the methods
		_, _ = c.Write([]byte{5, 0})
		if head := read(4); head[1] != 1 || head[3] != 3 { // CONNECT, a domain name
			t.Errorf("the request begins with %v", head)

			return
		}
		host, port := string(read(int(read(1)[0]))), read(2)
		mu.Lock()
		names = append(names, net.JoinHostPort(host, strconv.Itoa(int(port[0])<<8|int(port[1]))))
		mu.Unlock()
		there, err := net.Dial("tcp", to)
		if err != nil {
			t.Error(err)

			return
		}
		defer func() { _ = there.Close() }()
		_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
		go func() { _, _ = io.Copy(there, r); _ = there.Close() }()
		_, _ = io.Copy(c, there)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()

	return l.Addr().String(), func() []string {
		mu.Lock()
		defer mu.Unlock()

		return append([]string(nil), names...)
	}
}

const proxiedRoots = "MONOBANK_TEST_PROXIED_ROOTS"

// The clients that the SDK builds take the proxy from the environment, a SOCKS
// one too, and leave it to find the host. net/http reads the environment once,
// so the calls are made by a process of their own.
func TestProxy_socksFromTheEnvironment(t *testing.T) {
	const host = "bank.example"
	if roots := os.Getenv(proxiedRoots); roots != "" {
		certs, err := os.ReadFile(roots)
		require.NoError(t, err)
		pool := x509.NewCertPool()
		require.True(t, pool.AppendCertsFromPEM(certs))
		http.DefaultTransport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: pool}
		for name, call := range apis {
			// The answer of the server below: the whole way was gone.
			err := call(t, "https://"+host, nil)
			require.Error(t, err, name)
			assert.Contains(t, err.Error(), "418", name)
		}

		return
	}

	srv, _ := tlsServer(t, host, time.Now().Add(time.Hour), func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, host, r.Host)
		w.WriteHeader(http.StatusTeapot)
	})
	addr, asked := socksServer(t, srv.Listener.Addr().String())
	roots := t.TempDir() + "/roots.pem"
	require.NoError(t, os.WriteFile(roots, pem.EncodeToMemory(&pem.Block{
		Type: "CERTIFICATE", Bytes: srv.TLS.Certificates[0].Certificate[0],
	}), 0o600))

	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestProxy_socksFromTheEnvironment$", "-test.v")
	child.Env = append(os.Environ(), proxiedRoots+"="+roots,
		"HTTPS_PROXY=socks5h://"+addr, "https_proxy=", "NO_PROXY=", "no_proxy=")
	out, err := child.CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "--- PASS")
	require.NotEmpty(t, asked())
	for _, name := range asked() {
		assert.Equal(t, host+":443", name)
	}
}
