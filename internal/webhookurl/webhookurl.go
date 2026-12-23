// Package webhookurl checks the address that personal and corporate
// SetWebHook send to the bank. business.SaveWebhook builds on it and
// tightens it (an address is required, https only).
// personal.CreatePayment checks its callback address with it too.
package webhookurl

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Check reports whether raw may be sent as a webhook address. An empty
// raw passes, as an optional callback address does; SetWebHook refuses it
// itself. Otherwise raw must be an absolute https URL with a host
// (http only on a loopback host), without userinfo and without a
// fragment. A refusal wraps insecure for http on another host and
// invalid for everything else.
//
// The error never contains raw or a part of it, because the path of a
// webhook address is often a secret. That is also why the error of
// url.Parse is dropped instead of wrapped: it quotes its input.
func Check(raw string, invalid, insecure error) error {
	if raw == "" {
		return nil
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

// isLoopback uses the same definition as monobank.WithBaseURL.
func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}
