package monobank

import (
	"cmp"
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

// redactedPart replaces a query that appears on its own in an error.
const redactedPart = "[redacted]"

// redactedError is an error whose text has the request values removed.
// Unwrap returns the original, so errors.Is and errors.As reach it,
// together with fields such as url.Error.URL that keep the values for
// code that asks for them.
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }

func (e *redactedError) Unwrap() error { return e.err }

// Timeout reports what the original error reports, so that
// err.(net.Error).Timeout() gives the same answer as before.
func (e *redactedError) Timeout() bool {
	t, ok := e.err.(interface{ Timeout() bool }) //nolint:errorlint // mirrors the method of the original, as url.Error does

	return ok && t.Timeout()
}

// Temporary reports what the original error reports; see Timeout.
func (e *redactedError) Temporary() bool {
	t, ok := e.err.(interface{ Temporary() bool }) //nolint:errorlint // mirrors the method of the original, as url.Error does

	return ok && t.Temporary()
}

// redactError returns err with the values of the request URL removed
// from its text: the URL itself becomes its template, a path or query
// on its own becomes the template or [redactedPart], and each path
// segment or query value of at least 4 bytes is replaced on its own.
// Shorter ones match too much unrelated text.
//
// The text is scrubbed rather than rebuilt from *url.Error because a
// custom HTTPDoer, RoundTripper or CheckRedirect may put the URL in any
// wording. The URL of every *url.Error in the chain is scrubbed too:
// after a redirect it names the new target. An error whose text holds
// none of these is returned as it is.
//
// otelmonobank has the same function; keep both in sync.
func redactError(err error, reqURL *url.URL) error {
	if err == nil {
		return nil
	}
	var r replacer
	if reqURL != nil {
		r.addURL(reqURL, reqURL.String())
	}
	for _, raw := range urlErrorURLs(err, nil) {
		if u, perr := url.Parse(raw); perr == nil {
			r.addURL(u, raw)
		} else {
			r.add(raw, redactedPart)
		}
	}
	orig := err.Error()
	msg := r.apply(orig)
	if msg == orig {
		return err
	}

	return &redactedError{msg: msg, err: err}
}

// replacer collects the text replacements of [redactError].
type replacer struct {
	reps []replacement
}

type replacement struct{ from, to string }

func (r *replacer) add(from, to string) {
	// "/" alone carries nothing and would mangle the rest of the text.
	if len(from) > 1 && from != to {
		r.reps = append(r.reps, replacement{from, to})
	}
}

// addURL adds the replacements for u, which appears in the text as full.
func (r *replacer) addURL(u *url.URL, full string) {
	tmpl := routeTemplate(u.Path)
	pathHasValues := tmpl != u.Path
	if !pathHasValues && u.RawQuery == "" {
		return // holds no request values, for example an earlier template
	}
	if u.Host != "" {
		r.add(full, templateURL(u))
	} else {
		r.add(full, tmpl)
	}
	if u.RawQuery != "" {
		r.add(u.RequestURI(), tmpl)
		r.add(u.RawQuery, redactedPart)
	}
	if pathHasValues {
		r.add(u.EscapedPath(), tmpl)
		r.add(u.Path, tmpl)
		r.addSegments(u.Path, tmpl)
	}
	for _, vals := range u.Query() {
		for _, v := range vals {
			if len(v) >= 4 {
				r.add(v, redactedPart)
				r.add(url.QueryEscape(v), redactedPart)
			}
		}
	}
}

// addSegments adds each segment of path that tmpl replaces with a
// placeholder, if it is at least 4 bytes long.
func (r *replacer) addSegments(path, tmpl string) {
	segs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	tsegs := strings.Split(strings.TrimPrefix(tmpl, "/"), "/")
	for i := range min(len(segs), len(tsegs)) {
		if segs[i] != tsegs[i] && len(segs[i]) >= 4 {
			r.add(segs[i], tsegs[i])
			r.add(url.PathEscape(segs[i]), tsegs[i])
		}
	}
}

// apply makes the replacements in msg, longest first, so that a full
// URL is reduced to its template before its path or a segment alone is
// matched.
func (r *replacer) apply(msg string) string {
	slices.SortStableFunc(r.reps, func(a, b replacement) int {
		return cmp.Compare(len(b.from), len(a.from))
	})
	for _, rp := range r.reps {
		msg = strings.ReplaceAll(msg, rp.from, rp.to)
	}

	return msg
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
