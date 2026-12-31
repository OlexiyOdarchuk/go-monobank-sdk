package undoc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// The counts a report gives are clamped to these, which the validator
// accepts: a larger count says nothing more.
const (
	maxAttempt      = 100
	maxOtherHeaders = 10000
)

// maxPayload bounds a report's JSON. The body shapes are cut to fit,
// the response's first.
const maxPayload = 16 << 10

// SeenParts is what the SDK saw when it noticed the behaviour. A report
// takes from it only names from fixed lists, the JSON types of the
// bodies, the status, the handler's answer and the attempt number:
// never a value. Fill it where the behaviour is noticed and pass on
// only [SeenParts.Seen]: fmt prints the fields of a SeenParts stored in
// an unexported field.
type SeenParts struct {
	// Client is the package whose client made the request; zero for a
	// webhook.
	Client Client
	// Options are the client options that were set.
	Options Options
	// Attempt is the attempt the response answered, from 1.
	Attempt int
	// Query is the request's query. A report names a parameter only when
	// the SDK's clients set it.
	Query url.Values
	// RequestType is the model the request's JSON body was encoded from,
	// and RequestBody that body; nil when the request had none.
	RequestType reflect.Type
	RequestBody []byte
	// Status is the response's status; zero for a webhook.
	Status int
	// Header is the response's header, or the webhook request's. A
	// report names a header only when it is in a fixed list.
	Header http.Header
	// BodyType is the model the body decodes into, and Body the body: a
	// response's, or a webhook request's.
	BodyType reflect.Type
	Body     []byte
	// Answer is the status a webhook handler answered; zero for a
	// response.
	Answer int
}

// Seen is [SeenParts] behind a func. fmt prints a func as an address
// under every verb, while a pointer it may follow, so a Seen held in any
// struct, in an exported field or not, prints no value from the request
// or the response; slog and encoding/json get the masked view. The zero
// Seen is empty.
type Seen struct{ get func() *SeenParts }

// Seen copies the parts into a [Seen]. The maps and slices are shared,
// not copied: a report reads them once, while it is built.
func (p SeenParts) Seen() Seen { return Seen{func() *SeenParts { return &p }} }

func (s Seen) parts() SeenParts {
	if s.get == nil {
		return SeenParts{}
	}

	return *s.get()
}

// seenView is the masked view of [SeenParts]: what LogValue, Format and
// MarshalJSON show.
type seenView struct {
	Client           string   `json:"client"`
	Options          []string `json:"options"`
	Attempt          int      `json:"attempt"`
	Status           int      `json:"status"`
	Answer           int      `json:"answer"`
	QueryParams      int      `json:"queryParams"`
	Headers          int      `json:"headers"`
	RequestType      string   `json:"requestType"`
	RequestBodyBytes int      `json:"requestBodyBytes"`
	BodyType         string   `json:"bodyType"`
	BodyBytes        int      `json:"bodyBytes"`
}

func (p SeenParts) view() seenView {
	return seenView{
		Client: p.Client.String(), Options: p.Options.names(), Attempt: p.Attempt,
		Status: p.Status, Answer: p.Answer, QueryParams: len(p.Query), Headers: len(p.Header),
		RequestType: typeName(p.RequestType), RequestBodyBytes: len(p.RequestBody),
		BodyType: typeName(p.BodyType), BodyBytes: len(p.Body),
	}
}

// typeName names a model type for the log, or "" for none.
func typeName(t reflect.Type) string {
	if t == nil {
		return ""
	}

	return t.String()
}

// LogValue implements [slog.LogValuer]: the client, the options, the
// attempt, the statuses, how many query parameters and headers there
// were, the model types and the bodies' sizes. Never a body, a header,
// a query value or a name from them.
func (p SeenParts) LogValue() slog.Value {
	v := p.view()

	return slog.GroupValue(
		slog.String("client", v.Client),
		slog.Any("options", v.Options),
		slog.Int("attempt", v.Attempt),
		slog.Int("status", v.Status),
		slog.Int("answer", v.Answer),
		slog.Int("queryParams", v.QueryParams),
		slog.Int("headers", v.Headers),
		slog.String("requestType", v.RequestType),
		slog.Int("requestBodyBytes", v.RequestBodyBytes),
		slog.String("bodyType", v.BodyType),
		slog.Int("bodyBytes", v.BodyBytes),
	)
}

// Format prints, for every verb, the masked view that
// [SeenParts.LogValue] gives slog.
func (p SeenParts) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// MarshalJSON writes the masked view, so that a SeenParts inside a
// struct that slog's JSON handler or encoding/json writes shows no
// value either.
func (p SeenParts) MarshalJSON() ([]byte, error) { return json.Marshal(p.view()) }

// LogValue is [SeenParts.LogValue].
func (s Seen) LogValue() slog.Value { return s.parts().LogValue() }

// Format is [SeenParts.Format].
func (s Seen) Format(f fmt.State, verb rune) { redact.Format(f, verb, s.LogValue()) }

// MarshalJSON is [SeenParts.MarshalJSON].
func (s Seen) MarshalJSON() ([]byte, error) { return s.parts().MarshalJSON() }

// EnumHit is a value of a registered enum that the registry does not
// know, at a path. The payload carries only the value's JSON type, length
// and character class. The local link and warn show the value itself when
// it came as a string and is a plain word: at most 32 ASCII letters, digits
// and underscores, fewer than 5 of them digits. Any other value is "?"
// there.
type EnumHit struct {
	path   Path
	got    JSONType
	value  string
	length int
	class  string
	// withheld is set for a sensitive enum: the other fields are empty, and
	// a report gives the type as a string whatever came.
	withheld bool
}

// maxEnumLength bounds the length a payload gives.
const maxEnumLength = 64

// The character classes of an enum value, the only thing besides its
// length that the payload says about it.
var enumClasses = []string{
	"empty", "lowercase", "UPPERCASE", "camelCase", "PascalCase", "snake_case", "SCREAMING_SNAKE_CASE",
	"digits", "other",
}

func withheldHit(path Path) EnumHit { return EnumHit{path: path, got: String, withheld: true} }

func newEnumHit(path Path, value string, got JSONType) EnumHit {
	if sensitivePath(path.String()) {
		return withheldHit(path)
	}
	h := EnumHit{path: path, got: got, value: value}
	h.class, h.length = ValueFacts(value)
	if got != String || !enumValueShown(value) {
		h.value = unknownSeg
	}

	return h
}

// ValueFacts is what a report may say about a value the SDK does not know:
// its character class, and its length in characters, 64 at most. It is for
// a value outside a body, such as a header's, which has no [EnumHit].
func ValueFacts(v string) (class string, length int) {
	return enumClass(v), min(utf8.RuneCountInString(v), maxEnumLength)
}

// enumClass is the character class of v: how it is written, never what
// it says.
func enumClass(v string) string {
	if v == "" {
		return "empty"
	}
	var lower, upper, digit, under bool
	for i := range len(v) {
		switch c := v[i]; {
		case 'a' <= c && c <= 'z':
			lower = true
		case 'A' <= c && c <= 'Z':
			upper = true
		case '0' <= c && c <= '9':
			digit = true
		case c == '_':
			under = true
		default:
			return "other"
		}
	}
	first := v[0]
	switch {
	case !lower && !upper && !under && digit:
		return "digits"
	case under && !upper && lower:
		return "snake_case"
	case under && upper && !lower:
		return "SCREAMING_SNAKE_CASE"
	case under:
		return "other"
	case !upper:
		return "lowercase"
	case !lower:
		return "UPPERCASE"
	case 'a' <= first && first <= 'z':
		return "camelCase"
	case 'A' <= first && first <= 'Z':
		return "PascalCase"
	default:
		return "other"
	}
}

// enumValueShown reports whether an enum value may appear in the local
// link and warn; the payload never carries it.
// The rule keeps names such as "newCard" and leaves out anything that
// looks like an id, a number or text. It is the one place the rule is
// written: newEnumHit applies it, and the validator checks it.
func enumValueShown(v string) bool {
	if v == "" || len(v) > 32 {
		return false
	}
	digits := 0
	for i := range len(v) {
		c := v[i]
		switch {
		case '0' <= c && c <= '9':
			digits++
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', c == '_':
		default:
			return false
		}
	}

	return digits < 5
}

// FieldHit is a key the model does not have, inside the object at a
// path, with the JSON type of its value.
type FieldHit struct {
	path Path
	got  JSONType
}

func newFieldHit(object Path, got JSONType) FieldHit {
	return FieldHit{path: object.with(unknownSeg), got: got}
}

// Report is one undocumented behaviour, built from typed parts. It holds
// the names and JSON types the payload carries and nothing else from
// the request or the response.
type Report struct {
	kind   Kind
	where  Where
	action Action
	env    env

	client  Client
	options Options
	attempt int
	query   []string
	reqBody *shape

	status       int
	answer       int
	contentType  string
	headers      []string
	otherHeaders int
	rateLimit    bool
	retryAfter   bool
	respBody     *shape
	respCut      bool

	path     Path
	expected JSONType
	enum     bool
	inMap    bool
	got      JSONType
	value    string
	length   int
	class    string
	// withheld says that an unknown value is not described: got is its type
	// alone.
	withheld bool
	// hidden is that of [Mismatch].
	hidden bool
	// missing says that the field at path did not come. The payload cannot
	// say so, so it does not validate and nobody gets it.
	missing bool

	// payload is the report's JSON, cut to maxPayload when the shapes
	// allow it, with the depths of the shapes in it.
	payload             []byte
	respDepth, reqDepth int

	// sending is what the warn says about sending; [Publish] sets it.
	sending sending
}

// Unparsed is the report of a body that does not decode into
// s.BodyType. The path and the types come from [Registry.Mismatch]. A
// body that is not JSON has no type to report, so its report does not
// validate and is never sent; its warn is still given.
func (r *Registry) Unparsed(where Where, action Action, s Seen) *Report {
	return r.report(currentEnv(), Unparsed, where, action, s, nil, nil)
}

// unparsedAt is [Registry.Unparsed] for a body of which the field at path, as
// [mismatchAt] reads it, could not be used. It is about the first field that
// does not decode when there is no such field.
func (r *Registry) unparsedAt(where Where, action Action, s Seen, path string) *Report {
	rep := r.Unparsed(where, action, s)
	parts := s.parts()
	if parts.BodyType == nil || len(parts.Body) > maxScan || !json.Valid(parts.Body) {
		return rep
	}
	if m, ok := mismatchAt(parts.Body, r.schema(parts.BodyType), path); ok {
		rep.path, rep.expected, rep.got, rep.enum, rep.inMap, rep.hidden = m.path, m.expected, m.got, m.enum, m.inMap, m.hidden
		rep.fit()
	}

	return rep
}

// missing is the report of a body without the field at path, for the warn
// alone. A path that is not one of the model's leaves it at the last field
// that is.
func (r *Registry) missing(where Where, action Action, s Seen, path string) *Report {
	rep := r.report(currentEnv(), Unparsed, where, action, s, nil, nil)
	rep.path, rep.got, rep.enum, rep.inMap, rep.missing = Path{}, 0, false, false, true
	if t := s.parts().BodyType; t != nil {
		rep.path, rep.expected = r.schema(t).at(path)
	}
	rep.fit()

	return rep
}

// UnexpectedStatus is the report of a status, or an error body, the
// spec does not list.
func (r *Registry) UnexpectedStatus(where Where, action Action, s Seen) *Report {
	return r.report(currentEnv(), UnexpectedStatus, where, action, s, nil, nil)
}

// UnknownValue is the report of an enum value the registry does not
// know.
func (r *Registry) UnknownValue(where Where, action Action, s Seen, hit EnumHit) *Report {
	return r.report(currentEnv(), UnknownValue, where, action, s, &hit, nil)
}

// NewField is the report of a key the model does not have.
func (r *Registry) NewField(where Where, action Action, s Seen, hit FieldHit) *Report {
	return r.report(currentEnv(), NewField, where, action, s, nil, &hit)
}

func (r *Registry) report(e env, kind Kind, where Where, action Action, seen Seen, eh *EnumHit, fh *FieldHit) *Report {
	s := seen.parts()
	rep := &Report{
		kind: kind, where: where, action: action, env: e,
		client: s.Client, options: s.Options, attempt: min(max(s.Attempt, 1), maxAttempt),
		status: s.Status, answer: s.Answer,
	}
	rep.query = queryFacts(s.Query)
	rep.contentType, rep.headers, rep.otherHeaders, rep.rateLimit, rep.retryAfter = headerFacts(s.Header)
	rep.otherHeaders = min(rep.otherHeaders, maxOtherHeaders)
	if s.RequestType != nil && len(s.RequestBody) > 0 {
		if sh, ok, _ := bodyShape(s.RequestBody, r.schema(s.RequestType)); ok {
			rep.reqBody = sh
		}
	}
	var root *node
	if s.BodyType != nil {
		root = r.schema(s.BodyType)
	} else {
		root = &node{kind: opaqueNode}
	}
	if sh, ok, cut := bodyShape(s.Body, root); ok {
		rep.respBody, rep.respCut = sh, cut
	}

	switch kind {
	case Unparsed:
		rep.expected = root.jt
		if len(s.Body) <= maxScan && json.Valid(s.Body) {
			if m, ok := mismatch(s.Body, root, Path{}); ok {
				rep.path, rep.expected, rep.got, rep.enum, rep.inMap = m.path, m.expected, m.got, m.enum, m.inMap
				rep.hidden = m.hidden
			} else if typeOf(s.Body) == Null {
				rep.got = Null
			}
		}
	case UnexpectedStatus:
		rep.expected = Object
		if json.Valid(s.Body) {
			rep.got = typeOf(s.Body)
		}
	case UnknownValue:
		rep.path, rep.expected, rep.enum = eh.path, String, true
		rep.got, rep.value, rep.length, rep.class = eh.got, eh.value, eh.length, eh.class
		rep.withheld = eh.withheld
	case NewField:
		rep.path, rep.expected, rep.got = fh.path, Object, fh.got
	}
	if rep.got != 0 && sensitivePath(rep.path.String()) {
		rep.got = String // as in the shape
	}
	rep.fit()

	return rep
}

func queryFacts(q url.Values) []string {
	out := []string{}
	for k := range q {
		if i := index(queryNames, k); i >= 0 {
			out = append(out, queryNames[i])
		}
	}
	slices.Sort(out)

	return out
}

func headerFacts(h http.Header) (contentType string, names []string, other int, rateLimit, retryAfter bool) {
	contentType = otherContentType
	if mt, _, err := mime.ParseMediaType(h.Get("Content-Type")); err == nil {
		if i := index(contentTypes, strings.ToLower(mt)); i >= 0 {
			contentType = contentTypes[i]
		}
	}
	names = []string{}
	for k := range h {
		ck := http.CanonicalHeaderKey(k)
		if i := index(headerNames, ck); i >= 0 {
			names = append(names, headerNames[i])
		} else {
			other++
		}
		rateLimit = rateLimit || strings.HasPrefix(ck, rateLimitPrefix)
		retryAfter = retryAfter || ck == "Retry-After" || ck == rateLimitPrefix+"Retry-After-Seconds"
	}
	slices.Sort(names)
	names = slices.Compact(names)

	return contentType, names, other, rateLimit, retryAfter
}

// webhook reports whether the report is about a webhook delivery.
func (rep *Report) webhook() bool { return isWebhookWhere(rep.where.s) }

// fit renders the payload, cutting the response's body shape and then
// the request's until it is at most maxPayload bytes.
func (rep *Report) fit() {
	rep.respDepth, rep.reqDepth = rep.respBody.depth()+1, rep.reqBody.depth()+1
	for {
		rep.payload = marshal(rep.wire(rep.respDepth, rep.reqDepth))
		switch {
		case len(rep.payload) <= maxPayload:
			return
		case rep.respDepth > 0:
			rep.respDepth--
		case rep.reqDepth > 0:
			rep.reqDepth--
		default:
			return
		}
	}
}

// The payload, version 1. Field order follows the shared example; the
// fields of expected and got are in the order their names sort, so
// that their JSON is canonical for the signature.
type wireReport struct {
	V        int           `json:"v"`
	SDK      string        `json:"sdk"`
	Platform wirePlatform  `json:"platform"`
	Date     string        `json:"date"`
	Kind     string        `json:"kind"`
	Where    string        `json:"where"`
	Options  []string      `json:"options"`
	Request  *wireRequest  `json:"request"`
	Webhook  *wireWebhook  `json:"webhook"`
	Response *wireResponse `json:"response"`
	Expected wireExpected  `json:"expected"`
	Got      wireGot       `json:"got"`
	Action   string        `json:"action"`
}

type wirePlatform struct {
	OS   string `json:"os"`
	Arch string `json:"arch"`
}

type wireRequest struct {
	Client  string          `json:"client"`
	Query   []string        `json:"query"`
	Body    json.RawMessage `json:"body"`
	Attempt int             `json:"attempt"`
}

type wireWebhook struct {
	Signature string `json:"signature"`
	Answer    int    `json:"answer"`
}

type wireResponse struct {
	// Status is null for a webhook: the body is the delivery's.
	Status           *int            `json:"status"`
	ContentType      string          `json:"contentType"`
	Headers          []string        `json:"headers"`
	OtherHeaders     int             `json:"otherHeaders"`
	RateLimitHeaders bool            `json:"rateLimitHeaders"`
	RetryAfter       bool            `json:"retryAfter"`
	Body             json.RawMessage `json:"body"`
	BodyCut          bool            `json:"bodyCut"`
}

type wireExpected struct {
	Enum bool   `json:"enum,omitempty"`
	Path string `json:"path"`
	Type string `json:"type"`
}

// wireGot is the got part. For an unknown enum value it has the value's
// class and length, never the value; for a sensitive one only the type.
type wireGot struct {
	Class  string `json:"class,omitempty"`
	Length *int   `json:"length,omitempty"`
	Type   string `json:"type"`
}

// linkGot is the got part of the local link: the value itself, when it
// is a plain word, in place of its class and length.
type linkGot struct {
	Type  string          `json:"type,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
}

func (rep *Report) wire(respDepth, reqDepth int) wireReport {
	w := wireReport{
		V:        1,
		SDK:      rep.env.sdk(),
		Platform: wirePlatform{OS: rep.env.goos, Arch: rep.env.goarch},
		Date:     rep.env.date,
		Kind:     rep.kind.String(),
		Where:    rep.where.s,
		Options:  rep.options.names(),
		Expected: rep.wireExpected(),
		Got:      rep.wireGot(),
		Action:   rep.action.String(),
	}
	resp := &wireResponse{
		ContentType:      rep.contentType,
		Headers:          rep.headers,
		OtherHeaders:     rep.otherHeaders,
		RateLimitHeaders: rep.rateLimit,
		RetryAfter:       rep.retryAfter,
		Body:             shapeJSON(rep.respBody, respDepth),
		BodyCut:          rep.respCut || respDepth <= rep.respBody.depth(),
	}
	if rep.webhook() {
		w.Webhook = &wireWebhook{Signature: "valid", Answer: rep.answer}
	} else {
		status := rep.status
		resp.Status = &status
		w.Request = &wireRequest{
			Client:  rep.client.String(),
			Query:   rep.query,
			Body:    shapeJSON(rep.reqBody, reqDepth),
			Attempt: rep.attempt,
		}
	}
	w.Response = resp

	return w
}

func shapeJSON(s *shape, depth int) json.RawMessage {
	if s == nil {
		return nil
	}

	return s.appendJSON(nil, depth)
}

func (rep *Report) wireExpected() wireExpected {
	return wireExpected{Enum: rep.enum, Path: rep.path.String(), Type: rep.expected.String()}
}

func (rep *Report) wireGot() wireGot {
	g := wireGot{Type: rep.got.String()}
	if rep.kind == UnknownValue && !rep.withheld {
		n := rep.length
		g.Class, g.Length = rep.class, &n
	}

	return g
}

// marshal is v as compact JSON, without escaping <, > and &, the way
// canonical JSON writes them.
func marshal(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil
	}

	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// Kind is the report's kind.
func (rep *Report) Kind() Kind { return rep.kind }

// Where is where the SDK saw it.
func (rep *Report) Where() Where { return rep.where }

// JSON is a copy of the payload.
func (rep *Report) JSON() []byte { return bytes.Clone(rep.payload) }

// Signature identifies the behaviour, the same for every process and
// build that sees it: the hex sha256 of
// "v1|kind|where|expected|got|action", where expected and got are
// canonical JSON. The date, the version, the platform, the options, the
// headers and the body shapes are left out.
func (rep *Report) Signature() string {
	in := "v1|" + rep.kind.String() + "|" + rep.where.s + "|" + string(marshal(rep.wireExpected())) + "|" +
		string(marshal(rep.wireGot())) + "|" + rep.action.String()
	sum := sha256.Sum256([]byte(in))

	return hex.EncodeToString(sum[:])
}
