// Package webhookurl checks the address that personal and corporate
// SetWebHook send to the bank. business.SaveWebhook builds on it and
// tightens it (an address is required, https only).
// personal.CreatePayment checks its callback address with it too.
package webhookurl

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Check reports whether raw may be sent as a webhook address. An empty
// raw passes, as an optional callback address does; SetWebHook refuses it
// itself. Otherwise raw must be an absolute https URL with a host
// (http only on a loopback host), without userinfo and without a
// fragment. It must have no whitespace, a port, if any, from 1 to 65535 and
// a host that can exist. A refusal wraps insecure for http on another host
// and invalid for everything else.
//
// The error never contains raw or a part of it, because the path of a
// webhook address is often a secret. That is also why the error of
// url.Parse is dropped instead of wrapped: it quotes its input.
func Check(raw string, invalid, insecure error) error {
	if raw == "" {
		return nil
	}
	// url.Parse takes a space in the path or the query as it is.
	if strings.ContainsFunc(raw, unicode.IsSpace) {
		return fmt.Errorf("%w: it contains whitespace", invalid)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: it cannot be parsed", invalid)
	}
	secure := u.Scheme == "https"
	if !secure && u.Scheme != "http" {
		return fmt.Errorf("%w: the scheme must be https", invalid)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: it has no host", invalid)
	}
	if !validHost(host, strings.HasPrefix(u.Host, "[")) {
		return fmt.Errorf("%w: the host is not valid", invalid)
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return fmt.Errorf("%w: the port is not between 1 and 65535", invalid)
		}
	}
	if u.User != nil {
		return fmt.Errorf("%w: userinfo is not allowed", invalid)
	}
	// Looked up in raw: after a trailing "#" u.Fragment is empty.
	if strings.Contains(raw, "#") {
		return fmt.Errorf("%w: a fragment is not allowed", invalid)
	}
	if !secure && !isLoopback(host) {
		return insecure
	}

	return nil
}

// Limits of a DNS name (RFC 1035, section 2.3.4) without the root dot.
const (
	maxHostLength  = 253
	maxLabelLength = 63
)

// validHost reports whether host, without the brackets of an IPv6 address,
// can be an address or a DNS name. A name whose last label is all digits is
// read as an IPv4 address (WHATWG URL), so it must be a whole one. The underscore is not of a host name but occurs in
// the names of containers; characters outside ASCII are left to the bank.
func validHost(host string, bracketed bool) bool {
	if bracketed {
		addr, err := netip.ParseAddr(host)

		return err == nil && addr.Is6()
	}
	host = strings.TrimSuffix(host, ".")
	if utf8.RuneCountInString(host) > maxHostLength {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if label == "" || utf8.RuneCountInString(label) > maxLabelLength || strings.ContainsFunc(label, notInHost) {
			return false
		}
	}
	if strings.Trim(labels[len(labels)-1], "0123456789") != "" {
		return true
	}
	addr, err := netip.ParseAddr(host)

	return err == nil && addr.Is4()
}

func notInHost(r rune) bool {
	return r < utf8.RuneSelf && r != '-' && r != '_' &&
		(r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
}

// isLoopback uses the same definition as monobank.WithBaseURL.
func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}
