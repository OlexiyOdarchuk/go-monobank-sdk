package relay

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurl"
)

// dialStagger is how long an address may take to connect before the next one
// is tried beside it: the default of net.Dialer.FallbackDelay.
const dialStagger = 300 * time.Millisecond

// The address rules of relay/1 for targets registered over HTTP and for
// their validation GET. Targets from code are trusted and skip them.

var (
	// errBadURL is errCode BAD_REQUEST: the value is not a URL of a form
	// the relay reads.
	errBadURL = errors.New("relay: not a URL the relay reads")
	// errAddressForbidden is errCode TARGET_ADDRESS_FORBIDDEN.
	errAddressForbidden = errors.New("relay: target address forbidden")
)

// forbiddenIPv4 are the IPv4 ranges of the IANA special-purpose registries
// that are not globally reachable, as relay/1 lists them; both SDKs use
// this list, not their standard library's idea of "private".
var forbiddenIPv4 = []netip.Prefix{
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
}

// For IPv6 the rule is the other way round: only global unicast and the
// well-known NAT64 prefix are allowed, so a range assigned later stays
// forbidden until relay/1 names it.
var (
	globalUnicast = netip.MustParsePrefix("2000::/3")
	// forbiddenIPv6 are the ranges inside globalUnicast that are not for
	// targets.
	forbiddenIPv6 = []netip.Prefix{
		netip.MustParsePrefix("2001::/23"), // IETF protocol assignments, Teredo included
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("3fff::/20"),
	}
	// nat64 and sixToFour carry an IPv4 address and are checked by it.
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
)

// forbiddenAddr reports whether a target may not be at addr.
func forbiddenAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return true
	}
	if addr.Is4() {
		return inAny(forbiddenIPv4, addr)
	}
	if v4, ok := carriedIPv4(addr); ok {
		return inAny(forbiddenIPv4, v4)
	}

	return !globalUnicast.Contains(addr) || inAny(forbiddenIPv6, addr)
}

// carriedIPv4 returns the IPv4 address that a nat64 or a sixToFour address
// carries. The other bits of a sixToFour one do not count.
func carriedIPv4(addr netip.Addr) (netip.Addr, bool) {
	b := addr.As16()
	switch {
	case nat64.Contains(addr):
		return netip.AddrFrom4([4]byte(b[12:16])), true
	case sixToFour.Contains(addr):
		return netip.AddrFrom4([4]byte(b[2:6])), true
	default:
		return netip.Addr{}, false
	}
}

func inAny(prefixes []netip.Prefix, addr netip.Addr) bool {
	return slices.ContainsFunc(prefixes, func(p netip.Prefix) bool { return p.Contains(addr) })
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
	if ingress != "" && reachesIngress(u, ingress) {
		return fmt.Errorf("%w: it is the relay's own ingress", errAddressForbidden)
	}
	// What every address of the SDK must meet: no whitespace, no path segment
	// "..". Last, so that the ingress has one answer however it is spelled.
	return webhookurl.Check(raw, errBadURL, errBadURL)
}

// checkPort checks the port of a target: in canonical form, 443 or above 1024.
func checkPort(u *url.URL) error {
	return portAsWritten(u, errAddressForbidden, "443 or from 1025 to 65535",
		func(port int) bool { return port == 443 || port > 1024 })
}

// portAsWritten checks that u has no port, or one in canonical form that
// allowed takes. An error wraps invalid and gives rule, what the port must be.
func portAsWritten(u *url.URL, invalid error, rule string, allowed func(port int) bool) error {
	if strings.HasSuffix(u.Host, ":") {
		return fmt.Errorf("%w: the port is empty", invalid)
	}
	p := u.Port()
	if p == "" {
		return nil
	}
	n, err := strconv.Atoi(p)
	// A leading zero or a sign is not a port in canonical form.
	if err != nil || p[0] == '0' || p[0] == '+' || n > 65535 || !allowed(n) {
		return fmt.Errorf("%w: the port must be %s", invalid, rule)
	}

	return nil
}

// targetHost checks the host of a target: its form, and that an IP literal is
// globally reachable unless allowPrivate. It returns the address of a literal.
func targetHost(u *url.URL, allowPrivate bool) (netip.Addr, error) {
	addr, err := hostAsWritten(u, errAddressForbidden)
	if err != nil {
		return netip.Addr{}, err
	}
	if addr.IsValid() && !allowPrivate && forbiddenAddr(addr) {
		return netip.Addr{}, fmt.Errorf("%w: the address is not globally reachable", errAddressForbidden)
	}

	return addr, nil
}

// hostAsWritten returns the address of u if its host is an IP literal. An
// error, which wraps invalid, says that the host is neither a DNS name nor an
// IP address in canonical form. Letter case and the root dot do not matter.
func hostAsWritten(u *url.URL, invalid error) (netip.Addr, error) {
	if strings.ContainsRune(u.Host, '%') {
		return netip.Addr{}, fmt.Errorf("%w: the host must not be escaped", invalid)
	}
	// Before ToLower, which makes two characters ASCII: U+212A is k and U+0130
	// is i in lower case.
	if strings.ContainsFunc(u.Host, func(r rune) bool { return r >= utf8.RuneSelf }) {
		return netip.Addr{}, fmt.Errorf("%w: the host must be ASCII, a name in its xn-- form", invalid)
	}
	host := strings.ToLower(u.Hostname())
	addr, err := netip.ParseAddr(host)
	switch {
	case strings.HasPrefix(u.Host, "["):
		if err != nil || !addr.Is6() || addr.Zone() != "" || addr.String() != host {
			return netip.Addr{}, fmt.Errorf("%w: the host must be an IPv6 address in canonical form", invalid)
		}
	case err == nil:
		if !addr.Is4() || addr.String() != host {
			return netip.Addr{}, fmt.Errorf("%w: the host must be an IP address in canonical form", invalid)
		}
	case !validDNSName(host):
		return netip.Addr{}, fmt.Errorf("%w: the host must be a DNS name or an IP address in canonical form", invalid)
	}

	return addr, nil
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

// reachesIngress reports whether u may be served by the relay's ingress.
// It is wider than sameURL, as servers take more than one spelling of a
// path for the same: the scheme and the query do not count, nor a trailing
// dot of the host, nor how the path is escaped, or slashes and dots in it
// that change nothing. An IPv6 address that carries an IPv4 one is the same
// address in another form.
func reachesIngress(u *url.URL, ingress string) bool {
	v, err := url.Parse(ingress)
	if err != nil {
		return false
	}

	return location(u) == location(v)
}

func location(u *url.URL) string {
	port := u.Port()
	if port == "443" || port == "80" {
		port = ""
	}

	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if v4, ok := carriedIPv4(addr); ok {
			addr = v4
		}
		host = addr.String()
	}

	return host + ":" + port + path.Clean("/"+u.Path)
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
	// dial connects to one address: dialer's DialContext; a field so tests
	// can answer.
	dial func(ctx context.Context, network, address string) (net.Conn, error)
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
	d.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		return d.dialer.DialContext(ctx, network, address)
	}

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
// the first of its addresses that answers. It ends within deliveryTimeout:
// http.Transport gives it a context without the request's deadline.
func (d *targetDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, deliveryTimeout)
	defer cancel()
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

	return d.race(ctx, network, port, addrs)
}

// race connects to addrs, all checked before, in their order: the next one
// begins when one fails, or dialStagger after the last one began. The first
// connection wins. The others are cancelled, and closed if they were made
// all the same; race returns only when they have ended. If all fail, the
// error is the first address's.
func (d *targetDialer) race(ctx context.Context, network, port string, addrs []netip.Addr) (net.Conn, error) {
	type result struct {
		i    int
		conn net.Conn
		err  error
	}
	ctx, cancel := context.WithCancel(ctx)
	results := make(chan result)
	begun, running := 0, 0
	defer func() {
		cancel()
		for ; running > 0; running-- {
			if r := <-results; r.err == nil {
				_ = r.conn.Close()
			}
		}
	}()
	begin := func() {
		i := begun
		begun++
		running++
		go func() {
			conn, err := d.dial(ctx, network, net.JoinHostPort(addrs[i].String(), port))
			results <- result{i: i, conn: conn, err: err}
		}()
	}
	begin()
	timer := time.NewTimer(dialStagger)
	defer timer.Stop()
	var firstErr error
	for running > 0 {
		select {
		case r := <-results:
			running--
			if r.err == nil {
				return r.conn, nil
			}
			if r.i == 0 {
				firstErr = r.err
			}
		case <-timer.C:
		}
		if begun < len(addrs) && ctx.Err() == nil {
			begin()
			timer.Reset(dialStagger)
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
		// Nothing in the headers is used but the status.
		MaxResponseHeaderBytes: 64 << 10,
	}

	return &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
