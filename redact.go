package monobank

import (
	"cmp"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// routes are the SDK's endpoint paths that hold request values. A
// segment in braces stands for one path segment of the request (an
// account, IBAN, consent or payment id, a timestamp). Error strings and
// log records show these templates, not the values. A literal route
// keeps a path that the word rule in routeTemplate would otherwise
// reduce.
//
// otelmonobank has the same list. Keep both in sync with the packages:
// TestWithTracer_spansUseRouteTemplates in otelmonobank calls every SDK
// method that puts a value in the path.
var routes = splitRoutes(
	// personal and corporate
	"/personal/statement/{account}/{from}",
	"/personal/statement/{account}/{from}/{to}",
	// business
	"/ext/v1/statement/{account}/{from}",
	"/ext/v1/statement/{account}/{from}/{to}",
	"/ext/v1/accounts/{iban}",
	"/ext/v1/accounts/{iban}/balances",
	"/ext/v1/payment/{id}/state",
	"/ext/v1/payments/salary/registries/{id}/status",
	"/ext/v1/salary-contacts/{id}",
	// openbanking
	"/ext/v2/accounts/{account}/balances",
	"/ext/v2/accounts/{account}/transactions",
	"/ext/v2/consents/account-access/{consent}",
	"/ext/v2/consents/account-access/{consent}/status",
	"/ext/v2/consents/account-access/{consent}/authorisations",
	"/ext/v2/payments/{product}",
	"/ext/v2/payments/{product}/{payment}",
	"/ext/v2/payments/{product}/{payment}/status",
	"/ext/v2/payments/{product}/{payment}/authorisations",
	"/ext/v2/payments/{product}/{payment}/authorisations/{authorisation}",
	// acquiring: "t2p" is not a plain word
	"/api/merchant/t2p/terminal/list",
	"/api/merchant/t2p/terminal/payment/external/status",
)

func splitRoutes(paths ...string) [][]string {
	out := make([][]string, len(paths))
	for i, p := range paths {
		out[i] = strings.Split(strings.TrimPrefix(p, "/"), "/")
	}

	return out
}

// word is a path segment that reads as a fixed part of an API path
// ("statement", "client-info", "v1"). Identifiers and timestamps have
// digits or upper case, so they do not match.
var word = regexp.MustCompile(`^([a-z]+(-[a-z]+)*|v\d+)$`)

// routeTemplate returns path with its identifiers replaced: by the
// matching route of [routes], or else segment by segment, keeping words
// and replacing everything else with "{id}". A path the SDK does not
// know (a new endpoint, a request built by hand for Client.Do) thus
// still carries no identifier.
func routeTemplate(path string) string {
	segs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for _, r := range routes {
		if matchRoute(r, segs) {
			return "/" + strings.Join(r, "/")
		}
	}
	out := make([]string, len(segs))
	for i, s := range segs {
		if s == "" || word.MatchString(s) {
			out[i] = s
		} else {
			out[i] = "{id}"
		}
	}

	return "/" + strings.Join(out, "/")
}

func matchRoute(route, segs []string) bool {
	if len(route) != len(segs) {
		return false
	}
	for i, r := range route {
		if strings.HasPrefix(r, "{") {
			if segs[i] == "" {
				return false
			}
		} else if r != segs[i] {
			return false
		}
	}

	return true
}

// templateURL is u as error strings and log records show it: scheme,
// host and route template; no user info, no query.
func templateURL(u *url.URL) string {
	return u.Scheme + "://" + u.Host + routeTemplate(u.Path)
}

// templateURLString is [templateURL] for a URL held as a string.
func templateURLString(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return redactedPart
	}

	return templateURL(u)
}

// withoutQuery is u with neither query nor user info, for Debug records.
func withoutQuery(u *url.URL) string {
	return u.Scheme + "://" + u.Host + u.EscapedPath()
}

// templateURLError returns err with the URL of a top-level *url.Error
// replaced by its template. net/http wraps every transport failure in
// one, so this covers the errors of the default client. The copy keeps
// Op and Err, so errors.As, errors.Is and Timeout still work.
func templateURLError(err error) error {
	ue, ok := err.(*url.Error) //nolint:errorlint // only the top level is rebuilt
	if !ok {
		return err
	}

	return &url.Error{Op: ue.Op, URL: templateURLString(ue.URL), Err: ue.Err}
}

// redactedPart replaces a path or query in a logged error.
const redactedPart = "[redacted]"

// redactLogError returns err with every form of the request URL's path
// and query removed from its text, for the Warn record. It goes further
// than [templateURLError]: an error from a custom HTTPDoer,
// RoundTripper or CheckRedirect may put the URL in any wording, and
// such an error is returned to the caller as it is.
func redactLogError(err error, reqURL *url.URL) error {
	type replacement struct{ old, new string }
	var reps []replacement
	add := func(u *url.URL, full string) {
		if u.RawQuery == "" && routeTemplate(u.Path) == u.Path {
			return // holds no request values, for example an earlier template
		}
		if u.Host != "" {
			reps = append(reps, replacement{full, templateURL(u)})
		} else {
			reps = append(reps, replacement{full, routeTemplate(u.Path)})
		}
		for _, part := range []string{u.RequestURI(), u.EscapedPath(), u.Path, u.RawQuery} {
			// "/" alone carries nothing and would mangle the rest of the text.
			if len(part) > 1 {
				reps = append(reps, replacement{part, redactedPart})
			}
		}
		for _, vals := range u.Query() {
			for _, v := range vals {
				// Short values ("1", "uk") match too much unrelated text;
				// identifiers are longer.
				if len(v) >= 4 {
					reps = append(reps, replacement{v, redactedPart})
				}
			}
		}
	}

	if reqURL != nil {
		add(reqURL, reqURL.String())
	}
	for _, raw := range urlErrorURLs(err, nil) {
		if u, perr := url.Parse(raw); perr == nil {
			add(u, raw)
		} else if raw != "" {
			reps = append(reps, replacement{raw, redactedPart})
		}
	}

	// Longest first, so the full URL is reduced to its origin before
	// its path alone is matched.
	slices.SortStableFunc(reps, func(a, b replacement) int {
		return cmp.Compare(len(b.old), len(a.old))
	})
	msg := err.Error()
	for _, r := range reps {
		msg = strings.ReplaceAll(msg, r.old, r.new)
	}

	return errors.New(msg)
}

// urlErrorURLs appends the URL of every *url.Error in err's chain.
func urlErrorURLs(err error, out []string) []string {
	for err != nil {
		if ue, ok := err.(*url.Error); ok {
			out = append(out, ue.URL)
		}
		switch x := err.(type) {
		case interface{ Unwrap() []error }:
			for _, e := range x.Unwrap() {
				out = urlErrorURLs(e, out)
			}

			return out
		case interface{ Unwrap() error }:
			err = x.Unwrap()
		default:
			return out
		}
	}

	return out
}
