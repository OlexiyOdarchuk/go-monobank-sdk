package undoc

import (
	"reflect"
	"slices"
)

// Test hooks: the endpoint table and the walks that make hits come
// later, so tests build these parts directly.

var (
	WhereOf        = endpoint
	NewEnumHit     = newEnumHit
	NewFieldHit    = newFieldHit
	EnumValueShown = enumValueShown
)

const (
	MaxPayload = maxPayload
	MaxScan    = maxScan
)

// VersionOf is the version a report gives for a module.
var VersionOf = versionOf

// PathOf is a path of the given segments.
func PathOf(segs ...string) Path { return Path{segs} }

// Env is a fixed build and day for reproducible reports.
type Env struct{ Version, OS, Arch, GoVersion, Date string }

// Build makes a report as the exported builders do, with a fixed Env.
func (r *Registry) Build(e Env, kind Kind, where Where, action Action, s SeenParts, eh *EnumHit, fh *FieldHit) *Report {
	return r.report(env{version: e.Version, goos: e.OS, goarch: e.Arch, goVersion: e.GoVersion, date: e.Date},
		kind, where, action, s.Seen(), eh, fh)
}

// Types are the expected and the got types of a report.
func (rep *Report) Types() (expected, got JSONType) { return rep.expected, rep.got }

// Vocabulary is every fixed string a payload may hold.
func Vocabulary() []string {
	var out []string
	out = append(out, kindNames[1:]...)
	out = append(out, actionNames[1:]...)
	out = append(out, clientNames[1:]...)
	out = append(out, optionNames...)
	out = append(out, headerNames...)
	out = append(out, contentTypes...)
	out = append(out, otherContentType, "valid")
	out = append(out, enumClasses...)
	out = append(out, queryNames...)
	out = append(out, knownOS...)
	out = append(out, knownArch...)
	out = append(out, "v", "sdk", "platform", "os", "arch", "date", "kind", "where", "options", "request",
		"client", "query", "body", "attempt", "webhook", "signature", "answer", "response", "status",
		"contentType", "headers", "otherHeaders", "rateLimitHeaders", "retryAfter", "bodyCut", "expected",
		"path", "type", "enum", "got", "class", "length", "action")

	return out
}

// ParseTypes reads a type or a union of types.
func ParseTypes(s string) (JSONType, bool) { return parseTypes(s) }

// Shape is the shape of body against the schema of t, as a report
// writes it; ok is false when body is not JSON.
func (r *Registry) Shape(t reflect.Type, body []byte) (shape string, ok, cut bool) {
	s, ok, cut := bodyShape(body, r.schema(t))
	if !ok {
		return "", false, false
	}

	return string(s.appendJSON(nil, s.depth()+1)), true, cut
}

// EnumClass is the character class of v.
var EnumClass = enumClass

// Value is the value the hit keeps: the enum value, or "?".
func (h EnumHit) Value() string { return h.value }

// VocabOf is a vocabulary of the given parts, for tests that need one
// [NewVocab] would not build.
func VocabOf(where WhereSet, names Names) Vocab { return Vocab{where: where, names: names} }

// Names are the vocabulary's names.
func (v Vocab) Names() Names { return v.names }

// EndpointList is every endpoint of the table, as a report names it.
func EndpointList() []string {
	out := make([]string, 0, len(endpointRows))
	for i := range endpointRows {
		out = append(out, endpointRows[i].where())
	}

	return out
}

// SharedWhere and SharedFields are the lists of the report server.
func SharedWhere() []string  { return sharedWhere }
func SharedFields() []string { return sharedFields }

// ReverseEndpoints reverses the rows of the endpoint table.
func ReverseEndpoints() { slices.Reverse(endpointRows) }

// EndpointWith is an endpoint outside the table whose spec lists statuses.
func EndpointWith(statuses ...int) Endpoint {
	return Endpoint{&endpointRow{method: "GET", path: "/test/only", statuses: statuses}}
}
