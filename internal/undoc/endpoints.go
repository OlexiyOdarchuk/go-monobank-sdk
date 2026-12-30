package undoc

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
)

// endpointRow is one row of the table that scripts/check-undocumented.py
// writes: an endpoint as the spec spells it and the statuses it lists for
// it, none for an endpoint without a spec.
type endpointRow struct {
	method, path string
	statuses     []int
}

func (r *endpointRow) where() string { return r.method + " " + r.path }

func (r *endpointRow) lists4xx() bool {
	return slices.ContainsFunc(r.statuses, func(s int) bool { return s/100 == 4 })
}

// openBankingPrefix is in the request paths of openbanking; its spec has it
// in the server's address.
const openBankingPrefix = "/ext"

// optionalLast are the paths whose last segment the clients leave out when
// the period has no end.
var optionalLast = []string{
	"/personal/statement/{account}/{from}/{to}",
	"/ext/v1/statement/{account}/{from}/{to}",
}

// Endpoint is an endpoint of the bank. The zero Endpoint is one the table
// does not have.
type Endpoint struct{ row *endpointRow }

// EndpointOf finds the endpoint of a request that client made: its method
// and its path, without the query and the path of the base URL, as
// [net/url.URL.EscapedPath] gives it, so that an escaped "/" in an id stays
// in it. What it returns holds the spec's template, never a part of path.
func EndpointOf(client Client, method, path string) Endpoint {
	if client == ClientOpenBanking {
		var ok bool
		if path, ok = strings.CutPrefix(path, openBankingPrefix); !ok {
			return Endpoint{}
		}
	}
	segs := strings.Split(path, "/")
	var best *endpointRow
	params := 0
	for i := range endpointRows {
		row := &endpointRows[i]
		if row.method != method {
			continue
		}
		// "/salary-contacts/search" is itself, not a contact with that id.
		if n, ok := matchPath(row.path, segs); ok && (best == nil || n < params) {
			best, params = row, n
		}
	}

	return Endpoint{best}
}

// matchPath reports whether the segments of a request's path are those of
// template, and how many of them are parameters.
func matchPath(template string, segs []string) (params int, ok bool) {
	want := strings.Split(template, "/")
	if len(segs) == len(want)-1 && slices.Contains(optionalLast, template) {
		want = want[:len(segs)]
	}
	if len(segs) != len(want) {
		return 0, false
	}
	for i, w := range want {
		switch {
		case strings.HasPrefix(w, "{"):
			if segs[i] == "" {
				return 0, false
			}
			params++
		case segs[i] != w:
			return 0, false
		}
	}

	return params, true
}

// Where is the endpoint as a report names it, or [UnlistedEndpoint].
func (e Endpoint) Where() Where {
	if e.row == nil {
		return UnlistedEndpoint
	}

	return endpoint(e.row.method, e.row.path)
}

// Unexpected reports whether an error answer is worth a report: the spec
// does not list its status, or knownFormat is false, so its body is not an
// error of the API the client knows.
//
// It is false for what says more about the user's setup or network than
// about the API: 401, 403, 429, any 5xx, 404 on a path with an id, and a body
// that is empty, not JSON or longer than a report reads. It is false too
// for an endpoint without a spec, whose statuses nobody lists, and for a 400
// in a known format where the spec lists no 4xx at all: such a spec leaves
// the errors out. monobank-rs has the same rules.
func (e Endpoint) Unexpected(status int, knownFormat bool, body []byte) bool {
	if e.row == nil || len(e.row.statuses) == 0 {
		return false
	}
	switch {
	case status == http.StatusUnauthorized, status == http.StatusForbidden, status == http.StatusTooManyRequests,
		status >= http.StatusInternalServerError,
		status == http.StatusNotFound && strings.Contains(e.row.path, "{"):
		return false
	}
	if knownFormat && (slices.Contains(e.row.statuses, status) || status == http.StatusBadRequest && !e.row.lists4xx()) {
		return false
	}

	return len(body) <= maxScan && json.Valid(body)
}

// SharedVocab is the vocabulary of the report server: the endpoints, the
// webhooks and the JSON names it accepts. A report outside it is never
// sent.
var SharedVocab = sync.OnceValue(func() Vocab {
	n := Names{m: map[string]struct{}{}, exact: map[string]struct{}{}}
	for _, f := range sharedFields {
		n.m[strings.ToLower(f)] = struct{}{}
		n.exact[f] = struct{}{}
	}

	return Vocab{where: NewWhereSet(sharedWhere...), names: n}
})
