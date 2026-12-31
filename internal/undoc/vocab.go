package undoc

import (
	"math/bits"
	"slices"
	"strings"
)

// Every string a report holds comes from this file, from the JSON names
// of the SDK's models, or from the version and platform of the build.
// The types below have no exported constructor from a string, so a value
// from a request or a response cannot become one of them.

// Kind is what kind of undocumented behaviour a report describes.
type Kind uint8

// The kinds, in the vocabulary shared with monobank-rs.
const (
	// UnknownValue is a value of a string enum the SDK does not know.
	UnknownValue Kind = iota + 1
	// Unparsed is a body that does not decode into the SDK's model.
	Unparsed
	// UnexpectedStatus is a status, or an error body, the spec does not
	// list.
	UnexpectedStatus
	// NewField is a key the SDK's model does not have.
	NewField
)

var kindNames = [...]string{
	UnknownValue:     "unknown-value",
	Unparsed:         "unparsed",
	UnexpectedStatus: "unexpected-status",
	NewField:         "new-field",
}

// String is the kind's name on the wire, or "" for a value that is not
// one of the constants.
func (k Kind) String() string { return name(kindNames[:], int(k)) }

// Action is what the SDK did with the behaviour.
type Action uint8

// The actions, in the shared vocabulary.
const (
	DecodedAsUnknown Action = iota + 1
	ReturnedDecodeError
	ReturnedAPIError
	Answered200ToOnUnparsed
	Answered200ToOnUnknownType
	Answered400
	Answered500
	PassedRawToOnRequest
)

var actionNames = [...]string{
	DecodedAsUnknown:           "decoded-as-unknown",
	ReturnedDecodeError:        "returned-decode-error",
	ReturnedAPIError:           "returned-api-error",
	Answered200ToOnUnparsed:    "answered-200-to-OnUnparsed",
	Answered200ToOnUnknownType: "answered-200-to-OnUnknownType",
	Answered400:                "answered-400",
	Answered500:                "answered-500",
	PassedRawToOnRequest:       "passed-raw-to-OnRequest",
}

// actionText is each action as the reason sentence says it.
var actionText = [...]string{
	DecodedAsUnknown:           "decoded as unknown",
	ReturnedDecodeError:        "returned a decode error",
	ReturnedAPIError:           "returned an API error",
	Answered200ToOnUnparsed:    "answered 200 and passed the event to OnUnparsed",
	Answered200ToOnUnknownType: "answered 200 and passed the event to OnUnknownType",
	Answered400:                "answered 400",
	Answered500:                "answered 500",
	PassedRawToOnRequest:       "passed the raw body to OnRequest",
}

// String is the action's name on the wire, or "".
func (a Action) String() string { return name(actionNames[:], int(a)) }

// webhookOnly reports whether the action is a webhook handler's answer.
func (a Action) webhookOnly() bool {
	switch a {
	case Answered200ToOnUnparsed, Answered200ToOnUnknownType, Answered400, Answered500, PassedRawToOnRequest:
		return true
	default:
		return false
	}
}

// responseOnly reports whether the action is what a client call
// returned.
func (a Action) responseOnly() bool { return a == ReturnedDecodeError || a == ReturnedAPIError }

// JSONType is a set of JSON types. A field's expected type and the type
// that came are single types; a merged shape may hold several.
type JSONType uint8

// The JSON types, in the order their names sort, which is the order a
// union is written in ("integer|string").
const (
	Array JSONType = 1 << iota
	Bool
	Integer
	Null
	Number
	Object
	String
)

// typeNames is the one place the type names are spelled: shapes, the
// expected and got types, the validator and the tests all read it.
var typeNames = [...]string{"array", "boolean", "integer", "null", "number", "object", "string"}

// single reports whether t is exactly one type.
func (t JSONType) single() bool { return t != 0 && t&(t-1) == 0 && t < 1<<len(typeNames) }

// String writes the types joined by "|", or "" for none.
func (t JSONType) String() string {
	var b strings.Builder
	for i, n := range typeNames {
		if t&(1<<i) != 0 {
			if b.Len() > 0 {
				b.WriteByte('|')
			}
			b.WriteString(n)
		}
	}

	return b.String()
}

// article is the type with "a" or "an", for the reason sentence.
func (t JSONType) article() string {
	switch t {
	case Array, Integer, Object:
		return "an " + t.String()
	case Null:
		return "null"
	case Bool:
		return "a boolean"
	case 0:
		return "a value of another kind"
	default:
		if !t.single() {
			return "a value of another kind"
		}

		return "a " + t.String()
	}
}

// parseTypes reads a type or a union of types as String writes it. It
// accepts only the canonical spelling: names in order, no repeats.
func parseTypes(s string) (JSONType, bool) {
	var t JSONType
	last := -1
	for part := range strings.SplitSeq(s, "|") {
		i := index(typeNames[:], part)
		if i <= last {
			return 0, false
		}
		last = i
		t |= 1 << i
	}

	return t, t != 0
}

// Client is the package whose client made the request.
type Client uint8

// The packages with their own client.
const (
	ClientBank Client = iota + 1
	ClientPersonal
	ClientCorporate
	ClientBusiness
	ClientAcquiring
	ClientOpenBanking
	ClientInstallment
	ClientJar
)

var clientNames = [...]string{
	ClientBank:        "bank",
	ClientPersonal:    "personal",
	ClientCorporate:   "corporate",
	ClientBusiness:    "business",
	ClientAcquiring:   "acquiring",
	ClientOpenBanking: "openbanking",
	ClientInstallment: "installment",
	ClientJar:         "jar",
}

// String is the package's name, or "".
func (c Client) String() string { return name(clientNames[:], int(c)) }

// Options is a set of the client options that were set. Only their
// names reach a report, never their values.
type Options uint16

// The options.
const (
	OptRetry Options = 1 << iota
	OptUnsafeRetries
	OptRateLimiter
	OptHTTPClient
	OptBaseURL
	OptInsecureBaseURL
	OptLogger
	OptRequestHook
	OptResponseHook
	OptMaxResponseSize
	OptUserAgent
)

var optionNames = []string{
	"retry", "unsafe-retries", "rate-limiter", "http-client", "base-url", "insecure-base-url",
	"logger", "request-hook", "response-hook", "max-response-size", "user-agent",
}

// names lists the options that are set, sorted, as query and headers
// are.
func (o Options) names() []string {
	out := make([]string, 0, bits.OnesCount16(uint16(o)))
	for i, n := range optionNames {
		if o&(1<<i) != 0 {
			out = append(out, n)
		}
	}
	slices.Sort(out)

	return out
}

// Where is where the SDK saw the behaviour: an endpoint, as a method and
// the path template the spec spells, or a kind of webhook.
type Where struct{ s string }

// The kinds of webhook. Personal and corporate statement webhooks share
// one.
var (
	WebhookStatement   = Where{"webhook:statement"}
	WebhookAcquiring   = Where{"webhook:acquiring"}
	WebhookInstallment = Where{"webhook:installment"}
	WebhookBusiness    = Where{"webhook:business"}
)

// UnlistedEndpoint is the Where of a request whose path is not in the
// endpoint table, such as one built by hand for Client.Do. Its report
// gives the warn and the link, and never validates, so it is never
// sent.
var UnlistedEndpoint = Where{"endpoint:unlisted"}

// endpoint is the Where of an endpoint. Only the endpoint table and the
// tests build one.
func endpoint(method, template string) Where { return Where{method + " " + template} }

// String is the value on the wire.
func (w Where) String() string { return w.s }

func isWebhookWhere(s string) bool { return strings.HasPrefix(s, "webhook:") }

// WhereSet is the list of Where values the report server accepts. A
// report whose Where is not in it is never sent.
type WhereSet struct{ m map[string]struct{} }

// NewWhereSet makes a set of the given entries.
func NewWhereSet(entries ...string) WhereSet {
	m := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		m[e] = struct{}{}
	}

	return WhereSet{m}
}

func (s WhereSet) has(w string) bool {
	_, ok := s.m[w]

	return ok
}

// headerNames are the response headers a report names. Others are only
// counted.
var headerNames = []string{
	"Content-Length", "Content-Type", "Date", "Retry-After", "Server", "Trace-Id", "X-Request-Id",
}

// rateLimitPrefix starts the rate limit headers corp-api sends. A report
// says whether there were any, not which.
const rateLimitPrefix = "X-Rate-Limit-"

// contentTypes are the media types a report names; any other is
// "other".
var contentTypes = []string{
	"application/json", "application/octet-stream", "application/pdf", "application/xml",
	"text/csv", "text/html", "text/plain", "text/xml",
}

const otherContentType = "other"

// queryNames are the query parameters the SDK's clients set. A report
// names a parameter only when it is one of these, so a new one has to be
// added here and to the list in monobank-rs, whose Worker takes the reports.
var queryNames = []string{
	"bookingStatus", "cancelRef", "cardToken", "code", "cursor", "dateFrom", "dateTo", "direction", "email",
	"externalPaymentId", "externalReference", "from", "id", "identification", "invoiceId", "limit",
	"offset", "page", "pageId", "period", "qrId", "query", "requestId", "splitReceiverId", "status",
	"subscriptionId", "to", "walletId", "withBalance",
}

// sensitiveNames are the fields whose unknown values no report describes,
// the same two in monobank-rs and in the report server.
var sensitiveNames = []string{"documentType", "gender"}

// sensitivePath reports whether the field at path, as [Path.String] writes
// it, is one of sensitiveNames, or an element of it.
func sensitivePath(path string) bool {
	for strings.HasSuffix(path, elemSeg) {
		path = strings.TrimSuffix(path, elemSeg)
	}

	return index(sensitiveNames, path[strings.LastIndexByte(path, '.')+1:]) >= 0
}

// sensitiveKey reports whether a key of a body is one of sensitiveNames, in
// any case, as a decoder may read it.
func sensitiveKey(key string) bool {
	return slices.ContainsFunc(sensitiveNames, func(n string) bool { return strings.EqualFold(n, key) })
}

// The platforms Go builds for (go tool dist list).
var (
	knownOS = []string{
		"aix", "android", "darwin", "dragonfly", "freebsd", "illumos", "ios", "js", "linux",
		"netbsd", "openbsd", "plan9", "solaris", "wasip1", "windows",
	}
	knownArch = []string{
		"386", "amd64", "arm", "arm64", "loong64", "mips", "mips64", "mips64le", "mipsle",
		"ppc64", "ppc64le", "riscv64", "s390x", "wasm",
	}
)

// webhookAnswers are the statuses a handler's answer may have in a
// report.
var webhookAnswers = []int{200, 400, 500}

func name(names []string, i int) string {
	if i <= 0 || i >= len(names) {
		return ""
	}

	return names[i]
}

func index(names []string, s string) int {
	for i, n := range names {
		if n == s {
			return i
		}
	}

	return -1
}
