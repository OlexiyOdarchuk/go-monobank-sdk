package relay

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The ranges relay/1 forbids, IPv4 as the protocol lists them and IPv6 by
// its rule: everything but 2000::/3 and 64:ff9b::/96, less some ranges.
var protocolRanges = strings.Fields(`
	0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12
	192.0.0.0/24 192.0.2.0/24 192.88.99.0/24 192.168.0.0/16 198.18.0.0/15
	198.51.100.0/24 203.0.113.0/24 224.0.0.0/4 240.0.0.0/4 ::/128 ::1/128
	::ffff:0:0/96 64:ff9b:1::/48 100::/64 2001::/23 2001:db8::/32 3fff::/20
	4000::/2 8000::/1 fc00::/7 fe80::/10 ff00::/8`)

// lastAddr is the highest address of p.
func lastAddr(p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().AsSlice()
	for i := p.Bits(); i < len(b)*8; i++ {
		b[i/8] |= 0x80 >> (i % 8)
	}
	a, _ := netip.AddrFromSlice(b)

	return a
}

func TestEveryListedRangeIsForbidden(t *testing.T) {
	for _, s := range protocolRanges {
		p := netip.MustParsePrefix(s)
		assert.True(t, forbiddenAddr(p.Addr()), "first address of %s", s)
		assert.True(t, forbiddenAddr(lastAddr(p)), "last address of %s", s)
	}
	for _, s := range []string{
		"1.1.1.1", "8.8.8.8", "93.184.216.34", "100.63.255.255", "100.128.0.0", "172.15.255.255",
		"172.32.0.0", "192.0.1.255", "198.17.255.255", "198.20.0.0", "223.255.255.255",
		"2a00:1450:4001:82a::200e", "2001:4860:4860::8888", "2001:db9::1", "2002:808:808::1",
		"64:ff9b::808:808",
	} {
		assert.False(t, forbiddenAddr(netip.MustParseAddr(s)), s)
	}
}

func TestEmbeddedIPv4IsChecked(t *testing.T) {
	for _, s := range []string{
		"64:ff9b::7f00:1",  // 127.0.0.1 in the well-known NAT64 prefix
		"64:ff9b::a00:1",   // 10.0.0.1
		"2002:7f00:1::1",   // 6to4 of 127.0.0.1
		"2002:c0a8:101::1", // 6to4 of 192.168.1.1
	} {
		assert.True(t, forbiddenAddr(netip.MustParseAddr(s)), s)
	}
}

// forbiddenIPv6Addrs are addresses outside 2000::/3 and 64:ff9b::/96, and in
// the ranges inside 2000::/3 that are not for targets.
var forbiddenIPv6Addrs = []string{
	"::", "::1", "::7f00:1", "::a00:1", "::808:808", "::ffff:808:808", "::ffff:0:7f00:1",
	"64:ff9a:ffff:ffff:ffff:ffff:ffff:ffff", "64:ff9b::1:0:0",
	"64:ff9b:1::", "64:ff9b:1::808:808", "64:ff9b:1:ffff:ffff:ffff:ffff:ffff",
	"100::1", "100:0:0:1::", "1fff:ffff:ffff:ffff:ffff:ffff:ffff:ffff",
	"2001::", "2001::1", "2001:2::", "2001:10::", "2001:1ff:ffff:ffff:ffff:ffff:ffff:ffff",
	"2001:db8::", "2001:db8:ffff:ffff:ffff:ffff:ffff:ffff",
	"3fff::", "3fff:fff:ffff:ffff:ffff:ffff:ffff:ffff",
	"4000::", "4000::1", "5f00::", "fc00::1", "fe80::1", "fec0::", "ff02::1",
}

func TestIPv6TargetsAreAnAllowList(t *testing.T) {
	for _, s := range forbiddenIPv6Addrs {
		assert.True(t, forbiddenAddr(netip.MustParseAddr(s)), s)
	}
	assert.True(t, forbiddenAddr(netip.MustParseAddr("2a00::1%eth0")), "a zone")
	for _, s := range []string{
		"2000::", "2000:ffff:ffff:ffff:ffff:ffff:ffff:ffff", "2001:200::",
		"2001:db7:ffff:ffff:ffff:ffff:ffff:ffff", "2001:db9::", "2002:808:808::1",
		"3ffe:ffff:ffff:ffff:ffff:ffff:ffff:ffff", "3fff:1000::", "3fff:ffff:ffff:ffff:ffff:ffff:ffff:ffff",
		"64:ff9b::808:808",
	} {
		assert.False(t, forbiddenAddr(netip.MustParseAddr(s)), s)
	}
}

func TestIPv6LiteralsFollowTheAllowList(t *testing.T) {
	for _, s := range forbiddenIPv6Addrs {
		raw := "https://[" + netip.MustParseAddr(s).String() + "]/hook"
		require.ErrorIs(t, checkTargetURL(raw, "", false), errAddressForbidden, raw)
		assert.NoError(t, checkTargetURL(raw, "", true), "%s with private targets allowed", raw)
	}
}

func TestCheckTargetURL(t *testing.T) {
	const ingress = "https://relay.example/mono/hook?k=1"
	tests := []struct {
		url          string
		allowPrivate bool
		want         error // nil: allowed
	}{
		{"https://example.com/hook", false, nil},
		{"https://Example.COM:8443/hook?x=1", false, nil},
		{"https://example.com:443/hook", false, nil},
		{"https://example.com:1025/hook", false, nil},
		{"https://example.com./hook", false, nil},
		{"https://xn--bcher-kva.example/hook", false, nil},
		{"https://93.184.216.34/hook", false, nil},
		{"https://[2a00:1450:4001:82a::200e]/hook", false, nil},
		{"https://[2A00:1450:4001:82A::200E]/hook", false, nil},
		{"https://relay.example/mono/hook", false, errAddressForbidden},
		{"https://relay.example/mono/hook?k=2", false, errAddressForbidden},
		{"HTTPS://example.com/hook", false, nil},

		{"/hook", false, errBadURL},
		{"example.com/hook", false, errBadURL},
		{"https:///hook", false, errBadURL},
		{"https://example.com/hook#part", false, errBadURL},
		{"https://example.com/hook#", false, errBadURL},
		{"mailto:someone@example.com", false, errBadURL},
		{"https://exa mple.com/", false, errBadURL},

		{"http://example.com/hook", false, errAddressForbidden},
		{"ftp://example.com/hook", false, errAddressForbidden},
		{"https://user:pass@example.com/hook", false, errAddressForbidden},
		{"https://user@example.com/hook", false, errAddressForbidden},
		{"https://example.com:80/hook", false, errAddressForbidden},
		{"https://example.com:1024/hook", false, errAddressForbidden},
		{"https://example.com:0443/hook", false, errAddressForbidden},
		{"https://example.com:65536/hook", false, errAddressForbidden},
		{"https://example.com:/hook", false, errAddressForbidden},
		{"https://0x7f.1/hook", false, errAddressForbidden},
		{"https://2130706433/hook", false, errAddressForbidden},
		{"https://127.1/hook", false, errAddressForbidden},
		{"https://127.0.0.01/hook", false, errAddressForbidden},
		{"https://0177.0.0.1/hook", false, errAddressForbidden},
		{"https://1.2.3/hook", false, errAddressForbidden},
		{"https://0x7f000001/hook", false, errAddressForbidden},
		{"https://127.0.0.1/hook", false, errAddressForbidden},
		{"https://10.1.2.3/hook", false, errAddressForbidden},
		{"https://[::1]/hook", false, errAddressForbidden},
		{"https://[::ffff:8.8.8.8]/hook", false, errAddressForbidden},
		{"https://[::ffff:127.0.0.1]/hook", false, errAddressForbidden},
		{"https://[fe80::1%25eth0]/hook", false, errAddressForbidden},
		{"https://[2a00:1450:0::1]/hook", false, errAddressForbidden},
		{"https://[93.184.216.34]/hook", false, errBadURL},
		{"https://exa_mple.com/hook", false, errAddressForbidden},
		{"https://bücher.example/hook", false, errAddressForbidden},
		// In lower case these two are ASCII: k and i.
		{"https://e\u212aample.com/x", false, errAddressForbidden},
		{"https://\u0130ngress.example/x", false, errAddressForbidden},
		{"https://%65xample.com/hook", false, errBadURL},
		{"https://-example.com/hook", false, errAddressForbidden},
		{"https://example..com/hook", false, errAddressForbidden},
		{"https://" + strings.Repeat("a", 64) + ".example/hook", false, errAddressForbidden},
		{"https://relay.example/mono/hook?k=1", false, errAddressForbidden},
		{"https://RELAY.example:443/mono/hook?k=1", false, errAddressForbidden},

		{"https://10.1.2.3/hook", true, nil},
		{"https://[::1]:8443/hook", true, nil},
		{"http://10.1.2.3/hook", true, errAddressForbidden},
		{"https://0x7f.1/hook", true, errAddressForbidden},
		{"https://relay.example/mono/hook?k=1", true, errAddressForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			err := checkTargetURL(tt.url, ingress, tt.allowPrivate)
			if tt.want == nil {
				assert.NoError(t, err)

				return
			}
			require.ErrorIs(t, err, tt.want)
			assert.NotContains(t, err.Error(), "hook", "the error never quotes the URL")
		})
	}
}

func FuzzCheckTargetURL(f *testing.F) {
	for _, s := range []string{"https://example.com/x", "https://[::1]/", "https://0x7f.1/", "https://a:1/#"} {
		f.Add(s)
	}
	for _, s := range forbiddenIPv6Addrs {
		f.Add("https://[" + netip.MustParseAddr(s).String() + "]/")
	}
	f.Fuzz(func(t *testing.T, raw string) {
		err := checkTargetURL(raw, "https://relay.example/hook", false)
		if err == nil {
			// An accepted URL is https with a host that is no forbidden IP.
			u, perr := http.NewRequest(http.MethodGet, raw, nil)
			if perr != nil {
				t.Fatalf("accepted %q, which net/http cannot use: %v", raw, perr)
			}
			if !strings.EqualFold(u.URL.Scheme, "https") {
				t.Fatalf("accepted %q, which is not https", raw)
			}
			if a, perr := netip.ParseAddr(u.URL.Hostname()); perr == nil && forbiddenAddr(a) {
				t.Fatalf("accepted %q, a forbidden address", raw)
			}

			return
		}
		if !errors.Is(err, errBadURL) && !errors.Is(err, errAddressForbidden) {
			t.Fatalf("checkTargetURL(%q) = %v, which wraps neither error", raw, err)
		}
	})
}

// tlsTarget is a target on this machine that counts its requests.
func tlsTarget(t *testing.T, h http.HandlerFunc) (*httptest.Server, *tls.Config) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	tr, ok := srv.Client().Transport.(*http.Transport)
	require.True(t, ok)

	return srv, tr.TLSClientConfig
}

func targetClient(d *targetDialer, cfg *tls.Config) *http.Client {
	c := newTargetClient(d)
	if tr, ok := c.Transport.(*http.Transport); ok {
		tr.TLSClientConfig = cfg
	}

	return c
}

func TestTargetDialerRefusesForbiddenAddresses(t *testing.T) {
	var hits sync.Map
	srv, cfg := tlsTarget(t, func(_ http.ResponseWriter, r *http.Request) { hits.Store(r.URL.Path, true) })

	resp, err := targetClient(newTargetDialer(false), cfg).Get(srv.URL + "/strict")
	closeBody(resp)
	require.ErrorIs(t, err, errAddressForbidden)
	_, hit := hits.Load("/strict")
	assert.False(t, hit, "nothing reached the target")

	// localhost is a name: its addresses are checked when connecting.
	port := srv.URL[strings.LastIndexByte(srv.URL, ':')+1:]
	resp, err = targetClient(newTargetDialer(false), cfg).Get("https://localhost:" + port + "/name")
	closeBody(resp)
	require.ErrorIs(t, err, errAddressForbidden)

	resp, err = targetClient(newTargetDialer(true), cfg).Get(srv.URL + "/private")
	require.NoError(t, err, "the operator's switch allows private addresses")
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestTargetDialerResolvesOnEveryConnection(t *testing.T) {
	d := newTargetDialer(false)
	answers := [][]netip.Addr{
		{netip.MustParseAddr("93.184.216.34")},
		{netip.MustParseAddr("127.0.0.1")},
		{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("10.0.0.1")},
	}
	var lookups int
	d.lookup = func(context.Context, string) ([]netip.Addr, error) {
		lookups++

		return answers[lookups-1], nil
	}
	// The socket is never connected: Control records the address it
	// would connect to and stops there.
	var dialed []string
	d.dialer = net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		dialed = append(dialed, address)

		return errors.New("not connecting in a test")
	}}
	dial := func(ctx context.Context) error {
		conn, err := d.DialContext(ctx, "tcp", "rebind.example:443")
		if conn != nil {
			_ = conn.Close()
		}

		return err
	}
	ctx := context.Background()
	require.Error(t, dial(ctx))
	assert.Equal(t, []string{"93.184.216.34:443"}, dialed, "the checked address is the one dialed")

	err := dial(ctx)
	require.ErrorIs(t, err, errAddressForbidden, "the name now resolves to this machine")
	err = dial(ctx)
	require.ErrorIs(t, err, errAddressForbidden, "one forbidden address refuses the host")
	assert.Len(t, dialed, 1, "a refused host is not dialed")
	assert.Equal(t, 3, lookups)
}

func TestTargetDialerControlChecksTheSocketAddress(t *testing.T) {
	d := newTargetDialer(false)
	require.ErrorIs(t, d.control("tcp4", "127.0.0.1:443", nil), errAddressForbidden)
	require.ErrorIs(t, d.control("tcp6", "[::ffff:10.0.0.1]:443", nil), errAddressForbidden)
	require.ErrorIs(t, d.control("tcp", "not an address", nil), errAddressForbidden)
	require.NoError(t, d.control("tcp4", "93.184.216.34:443", nil))
	require.NoError(t, newTargetDialer(true).control("tcp4", "127.0.0.1:443", nil))
}

func TestTargetClientFollowsNoRedirectAndNoProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	var followed bool
	srv, cfg := tlsTarget(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed = true
		}
		assert.Empty(t, r.Header.Get("Accept-Encoding"))
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	})
	resp, err := targetClient(newTargetDialer(true), cfg).Get(srv.URL + "/hook")
	require.NoError(t, err, "the proxy from the environment is not used")
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusFound, resp.StatusCode)
	assert.False(t, followed)
}

func closeBody(resp *http.Response) {
	if resp != nil {
		_ = resp.Body.Close()
	}
}

// The dialer that newTargetDialer builds checks the socket's address
// itself, whatever led to it: a dial that skips DialContext's check, to
// a listener on this machine, is refused before it connects.
func TestTargetDialerChecksEverySocket(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	accepted := make(chan struct{}, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr == nil {
			accepted <- struct{}{}
			_ = conn.Close()
		}
	}()

	d := newTargetDialer(false)
	conn, err := d.dialer.DialContext(context.Background(), "tcp", ln.Addr().String())
	if conn != nil {
		_ = conn.Close()
	}
	require.ErrorIs(t, err, errAddressForbidden)
	select {
	case <-accepted:
		t.Fatal("a forbidden address was connected to")
	default:
	}

	open := newTargetDialer(true)
	conn, err = open.dialer.DialContext(context.Background(), "tcp", ln.Addr().String())
	require.NoError(t, err, "with private targets allowed the same dial connects")
	_ = conn.Close()
}

// The same address in another form is the relay's own ingress too.
func TestCheckTargetURL_ingressInAnotherForm(t *testing.T) {
	const hook = "/mono/hook"
	same := []string{
		"93.184.216.34",
		"[64:ff9b::5db8:d822]",   // RFC 6052, section 2.1
		"[2002:5db8:d822::]",     // RFC 3056, section 2
		"[2002:5db8:d822:1::1]",  // the rest does not count, as for a forbidden address
		"[::ffff:93.184.216.34]", // RFC 4291, section 2.5.5.2
	}
	other := []string{
		"93.184.216.35", "[64:ff9b::5db8:d823]", "[2002:5db8:d823::]", "[::ffff:93.184.216.35]",
		"[2606:4700::5db8:d822]", "[64:ff9b:1::5db8:d822]", "93-184-216-34.example",
	}
	for _, ingress := range same {
		for _, target := range same {
			err := checkTargetURL("https://"+target+hook, "https://"+ingress+hook, true)
			assert.ErrorContains(t, err, "the relay's own ingress", "%s, %s", target, ingress)
			assert.NoError(t, checkTargetURL("https://"+target+"/other", "https://"+ingress+hook, true), target)
			assert.NoError(t, checkTargetURL("https://"+target+":8443"+hook, "https://"+ingress+hook, true), target)
		}
		for _, target := range other {
			assert.NoError(t, checkTargetURL("https://"+target+hook, "https://"+ingress+hook, true), "%s, %s", target, ingress)
			assert.NoError(t, checkTargetURL("https://"+ingress+hook, "https://"+target+hook, true), "%s, %s", ingress, target)
		}
	}
}

func TestCheckTargetURL_portRule(t *testing.T) {
	for _, port := range []string{"0443", "0", "65536", "80", "1024", "08443"} {
		err := checkTargetURL("https://app.example:"+port+"/hook", "", false)
		assert.ErrorContains(t, err, "the port must be 443 or from 1025 to 65535", port)
	}
	assert.ErrorContains(t, checkTargetURL("https://app.example:/hook", "", false), "the port is empty")
}
