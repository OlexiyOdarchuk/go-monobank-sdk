package undoc

import (
	"crypto/sha256"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"time"
)

// Test hooks: the endpoint table and the walks that make hits come
// later, so tests build these parts directly.

var (
	WhereOf        = endpoint
	NewEnumHitAs   = newEnumHit
	NewFieldHit    = newFieldHit
	EnumValueShown = enumValueShown
)

// NewEnumHit is a hit of a value that came as a JSON string.
func NewEnumHit(path Path, value string) EnumHit { return newEnumHit(path, value, String) }

const (
	MaxPayload = maxPayload
	MaxScan    = maxScan
)

// VersionOf is the version a report gives for a module.
var VersionOf = versionOf

// StopForTests ends all looking for undocumented behaviour, or lets it go on.
func StopForTests(stop bool) { stopped.Store(stop) }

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

// Program is what kind of build the process is.
type Program struct{ Test, GoRun, Debug bool }

// Process is a process that reports are published from.
type Process struct {
	Program Program
	URL     string
	Now     time.Time
	Timeout time.Duration
}

func (p Program) program() program { return program{test: p.Test, goRun: p.GoRun, debug: p.Debug} }

// Publish is [Publish] from the process p.
func (p Process) Publish(l *slog.Logger, rep *Report, via Via) {
	publish(process{program: p.Program.program(), url: p.URL, now: p.Now, timeout: p.Timeout}, l, rep, via)
}

// ProgramOf and ThisProgram tell what kind of build a process is.
func ProgramOf(info *debug.BuildInfo, exe string, testFlags bool) Program {
	p := programOf(info, exe, testFlags)

	return Program{p.test, p.goRun, p.debug}
}

func ThisProgram() Program {
	p := thisProgram()

	return Program{p.test, p.goRun, p.debug}
}

// Held says why rep is not sent.
func Held(rep *Report, via Via, p Program) string { return held(rep, via, p.program()) }

const SendTimeout = sendTimeout

var FailureClass = failureClass

// Busy is how many deliveries run, Started whether one ever did, and
// WaitIdle waits until none does.
func Busy() int     { return len(slots) }
func Started() bool { return started.Load() }
func WaitIdle() {
	for range cap(slots) {
		slots <- struct{}{}
	}
	for range cap(slots) {
		<-slots
	}
}

// CurrentReportURL is where [Publish] would send in these tests.
func CurrentReportURL() string { return reportURL }

// ReverseEndpoints reverses the rows of the endpoint table.
func ReverseEndpoints() { slices.Reverse(endpointRows) }

// EndpointWith is an endpoint outside the table whose spec lists statuses.
func EndpointWith(statuses ...int) Endpoint {
	return Endpoint{&endpointRow{method: "GET", path: "/test/only", statuses: statuses}}
}

// SetReportTransport replaces the transport of the reports for one test.
func SetReportTransport(t interface{ Cleanup(func()) }, rt http.RoundTripper) {
	old := reportClient.Transport
	reportClient.Transport = rt
	t.Cleanup(func() { reportClient.Transport = old })
}

// Validated counts the payloads checked against the shared vocabulary.
func Validated() int { return int(validated.Load()) }

// ForgetStarted makes [Started] false again.
func ForgetStarted() { started.Store(false) }

// WindowStart is when the current hour of deliveries began.
func WindowStart() time.Time {
	mu.Lock()
	defer mu.Unlock()

	return st.window.start
}

// Begin and Deliver are the two halves of a send.
func (p Process) Begin(rep *Report) bool {
	_, send := begin(rep.Signature(), p.Now, false, true)

	return send
}

func (p Process) Deliver(l *slog.Logger, rep *Report) {
	slots <- struct{}{}
	deliver(process{program: p.Program.program(), url: p.URL, now: p.Now, timeout: p.Timeout}, l, rep, nil, false, true)
}

// Values, Unparsed and Status are those of [Answer] from the process p.
func (p Process) Values(a Answer, v any)                  { a.values(p.process(), v) }
func (p Process) Unparsed(a Answer, err error)            { a.unparsed(p.process(), err) }
func (p Process) Missing(a Answer, path string)           { a.missing(p.process(), path) }
func (p Process) Status(a Answer, e Endpoint, known bool) { a.status(p.process(), e, known) }

func (p Process) process() process {
	return process{program: p.Program.program(), url: p.URL, now: p.Now, timeout: p.Timeout}
}

// PassedOver remembers rep as [Answer] does after it published it, held or
// not, and reports whether the next answer passes it over.
func (p Process) PassedOver(rep *Report, held bool) bool {
	key := answerKey(sha256.Sum256(rep.payload))
	remember(key, behaviour{sig: rep.Signature(), value: rep.value, held: held})

	return passOver(p.process(), key)
}

// Built counts the reports that [Answer] built.
func Built() int { return int(built.Load()) }

// Lacks are those of paths, written as a report does, whose name the model t has
// neither as a field nor as [Registry.Unread]. What is under such a name, or
// where the model reads no names, is not looked at.
func (r *Registry) Lacks(t reflect.Type, paths []string) (out []string) {
	for _, path := range paths {
		n, segs := r.schema(t), strings.Split(strings.ReplaceAll(path, "[]", ".[]"), ".")
		for i, seg := range segs {
			if seg == "" {
				continue // the list is the body itself
			}
			if seg == elemSeg && n.kind == listNode {
				n = n.elem

				continue
			}
			at, ok := n.lookup(seg)
			if ok {
				n = n.fields[at].node

				continue
			}
			if i == len(segs)-1 && n.kind == structNode && !n.isUnread(seg) {
				out = append(out, path)
			}

			break
		}
	}

	return out
}

// Looked calls f for each endpoint and model that was looked at for new fields.
func Looked(f func(where string, models *Registry, model reflect.Type)) {
	mu.Lock()
	keys := slices.Collect(maps.Keys(st.looks))
	mu.Unlock()
	for _, key := range keys {
		f(key.where, key.models, key.model)
	}
}
