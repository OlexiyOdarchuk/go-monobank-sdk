// Package baseurl checks the base URL that an option of a client was given.
package baseurl

import (
	"net/url"
	"strconv"
	"strings"
)

// Problem says why requests cannot be built from u by adding a path, or
// returns "". A base URL has a scheme and a host, and no user info, query or
// fragment. The text repeats neither u nor the error of url.Parse, which
// quotes it.
func Problem(u string) string {
	parsed, err := url.Parse(u)
	switch {
	case err != nil:
		return "it cannot be parsed"
	case parsed.Scheme != "https" && parsed.Scheme != "http":
		return "the scheme must be https"
	case parsed.Hostname() == "":
		return "it has no host"
	case parsed.Port() != "" && !isPort(parsed.Port()):
		return "its port is not in 1..65535"
	case parsed.User != nil:
		return "it has user info"
	// url.Parse drops an empty query and an empty fragment.
	case strings.ContainsAny(u, "?#"):
		return "it has a query or a fragment"
	}

	return ""
}

func isPort(s string) bool {
	n, err := strconv.ParseUint(s, 10, 16)

	return err == nil && n > 0
}
