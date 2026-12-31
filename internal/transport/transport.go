// Package transport is the HTTP transport of the clients that the SDK builds
// itself: [http.DefaultTransport] with a shorter time to connect. A client or
// a transport of the caller's is never changed.
package transport

import (
	"context"
	"net"
	"net/http"
	"runtime"
	"sync"
	"time"
)

const (
	// Timeout bounds one attempt of a client that the SDK builds: the
	// connection, the request, and reading the whole answer. Without it a
	// stuck connection hangs a call that has no deadline in its context.
	Timeout = 60 * time.Second
	// ConnectTimeout bounds the lookup of the host and the TCP connection.
	// The TLS handshake after them has the limit of [http.DefaultTransport],
	// which is 10 s too.
	ConnectTimeout = 10 * time.Second
)

// original is what net/http puts into [http.DefaultTransport].
var original = http.DefaultTransport

// Replaced reports whether the program has put another transport into
// [http.DefaultTransport], which [Default] then uses. A change made to the
// fields of the transport that is there does not count.
func Replaced() bool {
	def, ok := http.DefaultTransport.(*http.Transport)

	return !ok || def != original
}

// Default is shared by the clients, and so are its connections.
var Default http.RoundTripper = &shared{}

// shared follows [http.DefaultTransport], as a client without a transport
// does: a program or a test that puts another one there gets its requests.
type shared struct {
	mu   sync.Mutex
	from *http.Transport
	own  *http.Transport
}

// Current returns the transport that rt sends the next request with: rt
// itself, or the one behind [Default].
func Current(rt http.RoundTripper) http.RoundTripper {
	if s, ok := rt.(*shared); ok {
		return s.current()
	}

	return rt
}

func (s *shared) current() http.RoundTripper {
	def, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.from != def {
		s.from, s.own = def, Limit(def.Clone())
	}

	return s.own
}

// RoundTrip implements [http.RoundTripper].
func (s *shared) RoundTrip(r *http.Request) (*http.Response, error) {
	return readableLocation{s.current()}.RoundTrip(r)
}

// CloseIdleConnections is what [http.Client.CloseIdleConnections] calls.
func (s *shared) CloseIdleConnections() {
	if c, ok := s.current().(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// Do sends req with h, a client that does not follow redirects. An answer that
// is a redirect is returned also when its Location cannot be parsed, without
// that header: [http.Client] would drop such an answer, and quote the header
// in the error.
func Do(h *http.Client, req *http.Request) (*http.Response, error) {
	if _, ok := h.Transport.(*shared); ok {
		return h.Do(req) // it does this itself
	}
	c := *h
	if c.Transport == nil {
		c.Transport = http.DefaultTransport
	}
	c.Transport = readableLocation{c.Transport}

	return c.Do(req)
}

// readableLocation is the transport next, but for a Location that cannot be
// parsed, which it leaves out.
type readableLocation struct{ next http.RoundTripper }

func (l readableLocation) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := l.next.RoundTrip(r)
	if resp == nil || err != nil {
		return resp, err
	}
	switch resp.StatusCode { // those that http.Client reads the header of
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return resp, nil
	}
	if _, bad := r.URL.Parse(resp.Header.Get("Location")); bad != nil {
		// A copy: the answer may be one that the caller's transport keeps.
		answer := *resp
		answer.Header = resp.Header.Clone()
		answer.Header.Del("Location")

		return &answer, nil
	}

	return resp, nil
}

// Limit makes tr give up connecting after [ConnectTimeout] and returns it. It
// keeps the way tr dials.
func Limit(tr *http.Transport) *http.Transport {
	dial := tr.DialContext
	if dial == nil {
		// On js net/http uses the Fetch API only without a dial function.
		if tr.Dial != nil || runtime.GOOS == "js" { //nolint:staticcheck // a caller may still set Dial
			return tr
		}
		dial = (&net.Dialer{}).DialContext
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, ConnectTimeout)
		defer cancel()

		return dial(ctx, network, addr)
	}

	return tr
}
