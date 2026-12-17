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
	return singleLine(u.Scheme + "://" + u.Host + routeTemplate(u.Path))
}

// singleLine drops line breaks, so that a URL cannot start a forged log
// record. A URL from url.Parse has none; this does not rely on that, and
// strings.ReplaceAll is the form CodeQL's go/log-injection query
// recognizes as a sanitizer.
func singleLine(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\n", ""), "\r", "")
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
	return singleLine(u.Scheme + "://" + u.Host + u.EscapedPath())
}

// redactedPart replaces a query that appears on its own in an error.
const redactedPart = "[redacted]"

// redactedBase is the part shared by [redactedError] and
// [redactedErrors]: they stand in for an error whose text holds request
// values.
type redactedBase struct {
	msg  string
	orig error // only for Timeout and Temporary; never unwrapped to
}

func (e *redactedBase) Error() string { return e.msg }

// Timeout reports what the replaced error reports, so that
// err.(net.Error).Timeout() gives the same answer as before.
func (e *redactedBase) Timeout() bool {
	t, ok := e.orig.(interface{ Timeout() bool }) //nolint:errorlint // mirrors the method of the replaced error, as url.Error does

	return ok && t.Timeout()
}

// Temporary reports what the replaced error reports; see Timeout.
func (e *redactedBase) Temporary() bool {
	t, ok := e.orig.(interface{ Temporary() bool }) //nolint:errorlint // mirrors the method of the replaced error, as url.Error does

	return ok && t.Temporary()
}

// redactedError replaces an error that wraps at most one error; Unwrap
// returns the scrubbed copy of it.
type redactedError struct {
	redactedBase
	inner error
}

func (e *redactedError) Unwrap() error { return e.inner }

// redactedErrors replaces an error that wraps several, as errors.Join
// does; Unwrap returns their scrubbed copies.
type redactedErrors struct {
	redactedBase
	inner []error
}

func (e *redactedErrors) Unwrap() []error { return e.inner }

// redactError returns a copy of err's chain without the values of the
// request URL: the URL becomes its template, a path or query on its own
// becomes the template or [redactedPart], and each path segment or query
// value of at least 4 bytes is replaced on its own. Shorter ones match
// too much unrelated text.
//
// Every level of the chain is scrubbed, because error trackers report
// the text of each one. A *url.Error is rebuilt with the template URL
// and a scrubbed Err, so it stays a *url.Error. Another error whose text
// holds values is replaced by a [redactedError] or [redactedErrors]. An
// error whose chain holds none is kept as it is, so errors.Is on context
// errors and errors.As for *net.OpError still work. errors.As no longer
// reaches a custom error type that holds the URL in its own text.
//
// The text is scrubbed rather than rebuilt because a custom HTTPDoer,
// RoundTripper or CheckRedirect may put the URL in any wording. The URL
// of every *url.Error in the chain is scrubbed too: after a redirect it
// names the new target.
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

	return r.scrub(err)
}

// replacer collects the text replacements of [redactError].
type replacer struct {
	reps []replacement
	rp   *strings.Replacer // built on first use, after every add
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

// apply makes the replacements in s in one pass. At each position the
// longest match wins, so a full URL is reduced to its template rather
// than its path or a segment alone, and text that a replacement inserts
// is not matched again.
func (r *replacer) apply(s string) string {
	if r.rp == nil {
		slices.SortStableFunc(r.reps, func(a, b replacement) int {
			return cmp.Compare(len(b.from), len(a.from))
		})
		pairs := make([]string, 0, 2*len(r.reps))
		for _, rp := range r.reps {
			pairs = append(pairs, rp.from, rp.to)
		}
		r.rp = strings.NewReplacer(pairs...)
	}

	return r.rp.Replace(s)
}

// errorText is err.Error(). ok is false if Error panics, as it does for
// a typed nil *url.Error. The panic value is not shown: it may hold
// anything.
func errorText(err error) (s string, ok bool) {
	defer func() {
		if recover() != nil {
			s, ok = "error text unavailable: Error method panicked", false
		}
	}()

	return err.Error(), true
}

// clean reports whether no error in err's chain, and no *url.Error URL
// in it, has text that the replacements change. An error whose Error
// panics is not clean: kept in the chain, it would have fmt print the
// panic value into the text of the levels above it.
func (r *replacer) clean(err error) bool {
	if err == nil {
		return true
	}
	if s, ok := errorText(err); !ok || r.apply(s) != s {
		return false
	}
	if ue, ok := err.(*url.Error); ok && ue != nil && r.apply(ue.URL) != ue.URL { //nolint:errorlint // each level is checked
		return false
	}
	switch x := err.(type) { //nolint:errorlint // walks the chain by hand
	case interface{ Unwrap() []error }:
		for _, e := range x.Unwrap() {
			if !r.clean(e) {
				return false
			}
		}
	case interface{ Unwrap() error }:
		return r.clean(x.Unwrap())
	}

	return true
}

// scrub returns err's chain with every level that holds values
// replaced; see [redactError].
func (r *replacer) scrub(err error) error {
	if r.clean(err) {
		return err
	}
	if ue, ok := err.(*url.Error); ok && ue == nil { //nolint:errorlint // rebuilds the chain level by level
		// No orig and no inner: Timeout, Temporary and Unwrap of a nil
		// *url.Error panic too.
		return &redactedError{redactedBase: redactedBase{msg: "<nil>"}}
	}
	base := redactedBase{orig: err}
	if s, ok := errorText(err); ok {
		base.msg = r.apply(s)
	} else {
		base.msg = s
	}
	switch x := err.(type) { //nolint:errorlint // rebuilds the chain level by level
	case *url.Error:
		return &url.Error{Op: x.Op, URL: r.apply(x.URL), Err: r.scrub(x.Err)}
	case interface{ Unwrap() []error }:
		inner := x.Unwrap()
		out := make([]error, len(inner))
		for i, e := range inner {
			out[i] = r.scrub(e)
		}

		return &redactedErrors{redactedBase: base, inner: out}
	case interface{ Unwrap() error }:
		return &redactedError{redactedBase: base, inner: r.scrub(x.Unwrap())}
	default:
		return &redactedError{redactedBase: base}
	}
}

// urlErrorURLs appends the URL of every *url.Error in err's chain.
func urlErrorURLs(err error, out []string) []string {
	for err != nil {
		if ue, ok := err.(*url.Error); ok {
			if ue == nil {
				return out // its Unwrap would panic
			}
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
