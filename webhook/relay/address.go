package relay

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The address rules of relay/1 for targets registered over HTTP and for
// their validation GET. Targets from code are trusted and skip them.

var (
	// errBadURL is errCode BAD_REQUEST: the value is not a URL of a form
	// the relay reads.
	errBadURL = errors.New("relay: not a URL the relay reads")
	// errAddressForbidden is errCode TARGET_ADDRESS_FORBIDDEN.
	errAddressForbidden = errors.New("relay: target address forbidden")
)

// forbiddenPrefixes are the ranges of the IANA special-purpose registries
// that are not globally reachable, as relay/1 lists them; both SDKs use
// this list, not their standard library's idea of "private".
var forbiddenPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("::ffff:0:0/96"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
}

// Ranges that carry an IPv4 address, checked by the address they carry.
var (
	nat64WellKnown = netip.MustParsePrefix("64:ff9b::/96")
	nat64Local     = netip.MustParsePrefix("64:ff9b:1::/48")
	sixToFour      = netip.MustParsePrefix("2002::/16")
)

// nat64Layouts are where RFC 6052 puts the IPv4 address for NAT64
// prefixes of length 48, 56, 64 and 96 (byte 8 is reserved). A network
// may use any of them within 64:ff9b:1::/48, so all are checked.
var nat64Layouts = [...][4]int{
	{6, 7, 9, 10},
	{7, 9, 10, 11},
	{9, 10, 11, 12},
	{12, 13, 14, 15},
}

// forbiddenAddr reports whether a target may not be at addr.
func forbiddenAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return true
	}
	for _, p := range forbiddenPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	if !addr.Is6() {
		return false
	}
	b := addr.As16()
	embedded := func(i [4]int) bool {
		return forbiddenAddr(netip.AddrFrom4([4]byte{b[i[0]], b[i[1]], b[i[2]], b[i[3]]}))
	}
	switch {
	case nat64WellKnown.Contains(addr):
		return embedded(nat64Layouts[3])
	case nat64Local.Contains(addr):
		for _, l := range nat64Layouts {
			if embedded(l) {
				return true
			}
		}
	case sixToFour.Contains(addr):
		return embedded([4]int{2, 3, 4, 5})
	}

	return false
}

// checkTargetURL checks a target URL sent over HTTP: an absolute https
// URL without user information or fragment, on port 443 or above 1024,
// whose host is a DNS name or an IP address in canonical form, not the
// relay's own ingress. An IP literal must be globally reachable unless
// allowPrivate. A refusal wraps errBadURL or errAddressForbidden and
// never quotes the URL, whose path is often a secret.
func checkTargetURL(raw, ingress string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Opaque != "" || u.Host == "" {
		return fmt.Errorf("%w: it must be an absolute URL with a host", errBadURL)
	}
	if strings.Contains(raw, "#") {
		return fmt.Errorf("%w: it must not have a fragment", errBadURL)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("%w: it must be https", errAddressForbidden)
	}
	if u.User != nil {
		return fmt.Errorf("%w: it must not have user information", errAddressForbidden)
	}
	if err := checkPort(u); err != nil {
		return err
	}
	if _, err := targetHost(u, allowPrivate); err != nil {
		return err
	}
	if ingress != "" && sameURL(u, ingress) {
		return fmt.Errorf("%w: it is the relay's own ingress", errAddressForbidden)
	}

	return nil
}

func checkPort(u *url.URL) error {
	if strings.HasSuffix(u.Host, ":") {
		return fmt.Errorf("%w: the port is empty", errAddressForbidden)
	}
	p := u.Port()
	if p == "" {
		return nil
	}
	n, err := strconv.Atoi(p)
	// A leading zero or a sign is not a port in canonical form.
	if err != nil || p[0] == '0' || p[0] == '+' || n > 65535 || (n != 443 && n <= 1024) {
		return fmt.Errorf("%w: the port must be 443 or from 1025 to 65535", errAddressForbidden)
	}

	return nil
}

// targetHost returns the host of u in lower case after checking its form,
// and its address if it is an IP literal.
func targetHost(u *url.URL, allowPrivate bool) (netip.Addr, error) {
	if strings.ContainsRune(u.Host, '%') {
		return netip.Addr{}, fmt.Errorf("%w: the host must not be escaped", errAddressForbidden)
	}
	host := strings.ToLower(u.Hostname())
	if strings.HasPrefix(u.Host, "[") {
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Is6() || addr.Zone() != "" || addr.String() != host {
			return netip.Addr{}, fmt.Errorf("%w: the host must be an IPv6 address in canonical form", errAddressForbidden)
		}
		if !allowPrivate && forbiddenAddr(addr) {
			return netip.Addr{}, fmt.Errorf("%w: the address is not globally reachable", errAddressForbidden)
		}

		return addr, nil
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if !addr.Is4() || addr.String() != host {
			return netip.Addr{}, fmt.Errorf("%w: the host must be an IP address in canonical form", errAddressForbidden)
		}
		if !allowPrivate && forbiddenAddr(addr) {
			return netip.Addr{}, fmt.Errorf("%w: the address is not globally reachable", errAddressForbidden)
		}

		return addr, nil
	}
	if !validDNSName(host) {
		return netip.Addr{}, fmt.Errorf("%w: the host must be a DNS name or an IP address in canonical form", errAddressForbidden)
	}

	return netip.Addr{}, nil
}

// validDNSName reports whether host is a DNS name of letters, digits and
// hyphens whose last label is not a number. Resolvers read 2130706433,
// 0x7f.1 and 127.1 as IPv4 addresses, so a name whose last label is all
// digits, or 0x and hex digits, is not a name.
func validDNSName(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for i := range len(l) {
			c := l[i]
			if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-') {
				return false
			}
		}
	}
	last := labels[len(labels)-1]
	if allDigits(last) {
		return false
	}
	if hex, ok := strings.CutPrefix(last, "0x"); ok {
		for i := range len(hex) {
			if !strings.ContainsRune("0123456789abcdef", rune(hex[i])) {
				return true
			}
		}

		return false
	}

	return true
}

// sameURL reports whether u is the URL raw as relay/1 compares URLs:
// scheme and host in lower case, a default port dropped, path and query
// exactly.
func sameURL(u *url.URL, raw string) bool {
	v, err := url.Parse(raw)
	if err != nil {
		return false
	}

	return urlIdentity(u) == urlIdentity(v)
}

func urlIdentity(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	out := scheme + "://" + host + u.EscapedPath()
	if u.RawQuery != "" || u.ForceQuery {
		out += "?" + u.RawQuery
	}

	return out
}

// targetDialer connects to targets registered over HTTP. It resolves the
// host on every connection, refuses the host when any of its addresses is
// not globally reachable, and connects to an address it checked, so a
// name that resolves elsewhere between two connections is checked again.
// TLS still uses the host name: http.Transport takes it from the URL.
type targetDialer struct {
	allowPrivate bool
	// lookup resolves a host; a field so tests can answer.
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	dialer net.Dialer
}

func newTargetDialer(allowPrivate bool) *targetDialer {
	d := &targetDialer{allowPrivate: allowPrivate}
	d.lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
		addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		// The resolver may give an A record as an IPv4-mapped IPv6
		// address; the IPv4 address is what is dialed and checked.
		for i, a := range addrs {
			addrs[i] = a.Unmap()
		}

		return addrs, err
	}
	d.dialer = net.Dialer{Timeout: deliveryTimeout, Control: d.control}

	return d
}

// control checks the address of every socket once more, before it
// connects: whatever led to it, a forbidden address is never dialed.
func (d *targetDialer) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || (!d.allowPrivate && forbiddenAddr(ap.Addr())) {
		return fmt.Errorf("%w: the address is not globally reachable", errAddressForbidden)
	}

	return nil
}

// DialContext resolves and checks the host of address, then connects to
// the first of its addresses that answers.
func (d *targetDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errBadURL, err)
	}
	var addrs []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{ip}
	} else {
		addrs, err = d.lookup(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("relay: the target's host could not be resolved: %w", err)
		}
	}
	if len(addrs) == 0 {
		return nil, errors.New("relay: the target's host has no address")
	}
	if !d.allowPrivate {
		for _, a := range addrs {
			if forbiddenAddr(a) {
				return nil, fmt.Errorf("%w: the host has an address that is not globally reachable", errAddressForbidden)
			}
		}
	}
	var firstErr error
	for _, a := range addrs {
		conn, err := d.dialer.DialContext(ctx, network, net.JoinHostPort(a.String(), port))
		if err == nil {
			return conn, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}

	return nil, firstErr
}

// newTargetClient is the client for targets registered over HTTP: the
// dialer above, no redirects, no proxies from the environment, no
// Accept-Encoding of its own.
func newTargetClient(d *targetDialer) *http.Client {
	tr := &http.Transport{
		DialContext:           d.DialContext,
		Proxy:                 nil,
		DisableCompression:    true,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   deliveryTimeout,
		ResponseHeaderTimeout: deliveryTimeout,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          100,
	}

	return &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
