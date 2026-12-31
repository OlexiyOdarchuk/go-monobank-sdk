package undoc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrInvalid is wrapped by the error [Validate] returns. Its text names
// the field, never the field's value.
var ErrInvalid = errors.New("undoc: report outside the shared vocabulary")

// Vocab is what a report may name besides the fixed lists: the where
// values the report server accepts, and the JSON names of the SDK's own
// models. Build it with [NewVocab]; its fields are unexported so that
// nothing can widen it afterwards.
type Vocab struct {
	where WhereSet
	names Names
}

// NewVocab builds the vocabulary once, from the SDK's fixed list of
// models. The names never come from a report's own body type: that type
// may be the caller's model, and its names are not the SDK's to send.
func NewVocab(where WhereSet, r *Registry, models ...reflect.Type) Vocab {
	return Vocab{where: where, names: r.NamesOf(models...)}
}

// HasWhere reports whether where is in the vocabulary.
func (v Vocab) HasWhere(where string) bool { return v.where.has(where) }

// HasName reports whether name is in the vocabulary, in any case.
func (v Vocab) HasName(name string) bool { return v.names.Has(name) }

// Validate checks a payload against the vocabulary the report server
// accepts, field by field, and refuses anything else: an unknown or
// missing field, a string outside the fixed lists, a where outside
// the vocabulary's where values, a key or a path segment outside its names, a shape that is not
// names and types. A report that fails is never sent.
func Validate(payload []byte, v Vocab) error {
	allowed := v.where
	if len(payload) > maxPayload {
		return invalid("payload", "longer than 16 KiB")
	}
	// The vocabulary needs no escapes, and the writer writes compact JSON:
	// anything else did not come from it.
	if bytes.IndexByte(payload, '\\') >= 0 {
		return invalid("payload", "an escape")
	}
	var compact bytes.Buffer
	if json.Compact(&compact, payload) != nil || !bytes.Equal(compact.Bytes(), payload) {
		return invalid("payload", "not compact JSON")
	}
	var top map[string]json.RawMessage
	if err := strictObject(payload, &top, "v", "sdk", "platform", "date", "kind", "where", "options",
		"request", "webhook", "response", "expected", "got", "action"); err != nil {
		return invalid("payload", err.Error())
	}
	if string(top["v"]) != "1" {
		return invalid("v", "not 1")
	}
	sdk, err := str(top["sdk"])
	if err != nil || !validSDK(sdk) {
		return invalid("sdk", "not go-monobank-sdk and a semantic version")
	}
	if verr := validPlatform(top["platform"]); verr != nil {
		return invalid("platform", verr.Error())
	}
	date, err := str(top["date"])
	day, perr := time.Parse(time.DateOnly, date)
	if err != nil || perr != nil || day.Before(firstDay) || day.After(time.Now().UTC().AddDate(0, 0, 1)) {
		return invalid("date", "not a plausible date")
	}
	kindName, err := str(top["kind"])
	kind := Kind(index(kindNames[:], kindName))
	if err != nil || kind.String() == "" {
		return invalid("kind", "not a kind")
	}
	where, err := str(top["where"])
	if err != nil || !allowed.has(where) || where == UnlistedEndpoint.s {
		return invalid("where", "not in the list")
	}
	webhook := isWebhookWhere(where)
	actionName, err := str(top["action"])
	action := Action(index(actionNames[:], actionName))
	if err != nil || action.String() == "" {
		return invalid("action", "not an action")
	}
	if webhook && action.responseOnly() || !webhook && action.webhookOnly() {
		return invalid("action", "not one for this where")
	}
	if !slices.Contains(kindActions[kind], action) {
		return invalid("action", "not one for this kind")
	}
	if verr := validSortedNames(top["options"], optionNames); verr != nil {
		return invalid("options", verr.Error())
	}
	if verr := validRequest(top["request"], webhook, v.names); verr != nil {
		return invalid("request", verr.Error())
	}
	if verr := validWebhook(top["webhook"], webhook, action); verr != nil {
		return invalid("webhook", verr.Error())
	}
	if verr := validResponse(top["response"], webhook, v.names); verr != nil {
		return invalid("response", verr.Error())
	}
	enum, path, err := validExpected(top["expected"], kind, v.names)
	if err != nil {
		return invalid("expected", err.Error())
	}
	if verr := validGot(top["got"], kind, enum, path); verr != nil {
		return invalid("got", verr.Error())
	}

	return nil
}

// Validate checks the report's payload; see [Validate].
func (rep *Report) Validate(v Vocab) error { return Validate(rep.payload, v) }

// firstDay is the earliest date a report may have: the first version
// that writes reports is later.
var firstDay = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// kindActions are the actions each kind may come with.
var kindActions = map[Kind][]Action{
	UnknownValue:     {DecodedAsUnknown, Answered200ToOnUnknownType},
	Unparsed:         {ReturnedDecodeError, Answered200ToOnUnparsed, Answered400, Answered500, PassedRawToOnRequest},
	UnexpectedStatus: {ReturnedAPIError},
	NewField:         {DecodedAsUnknown},
}

// answerOf is the answer each handler action implies.
var answerOf = map[Action]int{
	Answered200ToOnUnparsed: 200, Answered200ToOnUnknownType: 200, Answered400: 400, Answered500: 500,
}

func invalid(field, why string) error { return fmt.Errorf("%w: %s: %s", ErrInvalid, field, why) }

// strictObject decodes raw, a JSON object with exactly the given keys,
// each once.
func strictObject(raw []byte, out *map[string]json.RawMessage, keys ...string) error {
	return object(raw, out, keys, nil)
}

// object decodes raw, a JSON object with each of required once, and each
// of optional at most once, and no other key.
func object(raw []byte, out *map[string]json.RawMessage, required, optional []string) error {
	if firstByte(raw) != '{' {
		return errors.New("not an object")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return errors.New("not JSON")
	}
	m := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return errors.New("not JSON")
		}
		k, _ := tok.(string)
		if !slices.Contains(required, k) && !slices.Contains(optional, k) {
			return errors.New("a field outside the list")
		}
		if _, dup := m[k]; dup {
			return errors.New("a repeated field")
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return errors.New("not JSON")
		}
		m[k] = v
	}
	if _, err := dec.Token(); err != nil {
		return errors.New("not JSON")
	}
	if _, err := dec.Token(); !isEOF(err) {
		return errors.New("data after the object")
	}
	for _, k := range required {
		if _, ok := m[k]; !ok {
			return errors.New("a missing field")
		}
	}
	*out = m

	return nil
}

func isNull(raw json.RawMessage) bool { return string(raw) == "null" }

// str is raw as a string, refusing escapes other than the plain ones: a
// value of the vocabulary needs none.
func str(raw json.RawMessage) (string, error) {
	if len(raw) < 2 || raw[0] != '"' || bytes.IndexByte(raw, '\\') >= 0 {
		return "", errors.New("not a plain string")
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", errors.New("not a string")
	}

	return s, nil
}

func integer(raw json.RawMessage, lo, hi int) (int, error) {
	n, err := strconv.Atoi(string(raw))
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("not an integer from %d to %d", lo, hi)
	}

	return n, nil
}

func boolean(raw json.RawMessage) error {
	if s := string(raw); s != "true" && s != "false" {
		return errors.New("not a boolean")
	}

	return nil
}

// semver is a plain release version without a leading "v": no
// pre-release tag, no build metadata, so no pseudo-version either, and
// not 0.0.0, which no release has. A number has at most four digits, as the
// report server wants. A build of anything else only warns.
var semver = regexp.MustCompile(`^(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3})$`)

func validSDK(s string) bool {
	v, ok := strings.CutPrefix(s, sdkName+" ")

	return ok && v != "0.0.0" && semver.MatchString(v)
}

func validPlatform(raw json.RawMessage) error {
	var m map[string]json.RawMessage
	if err := strictObject(raw, &m, "os", "arch"); err != nil {
		return err
	}
	osName, err := str(m["os"])
	if err != nil || index(knownOS, osName) < 0 {
		return errors.New("os not in the list")
	}
	arch, err := str(m["arch"])
	if err != nil || index(knownArch, arch) < 0 {
		return errors.New("arch not in the list")
	}

	return nil
}

// validSortedNames checks a sorted array of distinct names from list.
func validSortedNames(raw json.RawMessage, list []string) error {
	if err := validNames(raw, list, false); err != nil {
		return err
	}
	var names []string
	if json.Unmarshal(raw, &names) != nil || !slices.IsSorted(names) {
		return errors.New("names not sorted")
	}

	return nil
}

// validNames checks an array of distinct names from list, in the list's
// order when ordered.
func validNames(raw json.RawMessage, list []string, ordered bool) error {
	var items []json.RawMessage
	if firstByte(raw) != '[' || json.Unmarshal(raw, &items) != nil {
		return errors.New("not an array")
	}
	last := -1
	seen := map[int]bool{}
	for _, it := range items {
		s, err := str(it)
		i := index(list, s)
		if err != nil || i < 0 {
			return errors.New("a name outside the list")
		}
		if seen[i] || ordered && i < last {
			return errors.New("names repeated or out of order")
		}
		seen[i], last = true, i
	}

	return nil
}

func validRequest(raw json.RawMessage, webhook bool, names Names) error {
	if webhook || isNull(raw) {
		if !webhook || !isNull(raw) {
			return errors.New("must be null exactly for a webhook")
		}

		return nil
	}
	var m map[string]json.RawMessage
	if err := strictObject(raw, &m, "client", "query", "body", "attempt"); err != nil {
		return err
	}
	client, err := str(m["client"])
	if err != nil || Client(index(clientNames[:], client)).String() == "" {
		return errors.New("client not in the list")
	}
	var query []string
	if err := validNames(m["query"], queryNames, false); err != nil {
		return fmt.Errorf("query: %w", err)
	}
	if json.Unmarshal(m["query"], &query) != nil || !slices.IsSorted(query) {
		return errors.New("query not sorted")
	}
	if err := validShape(m["body"], names); err != nil {
		return fmt.Errorf("body: %w", err)
	}
	if _, err := integer(m["attempt"], 1, maxAttempt); err != nil {
		return fmt.Errorf("attempt: %w", err)
	}

	return nil
}

func validWebhook(raw json.RawMessage, webhook bool, action Action) error {
	if !webhook || isNull(raw) {
		if webhook || !isNull(raw) {
			return errors.New("must be set exactly for a webhook")
		}

		return nil
	}
	var m map[string]json.RawMessage
	if err := strictObject(raw, &m, "signature", "answer"); err != nil {
		return err
	}
	if s, err := str(m["signature"]); err != nil || s != "valid" {
		return errors.New("signature not valid")
	}
	n, err := integer(m["answer"], 100, 599)
	if err != nil || !slices.Contains(webhookAnswers, n) {
		return errors.New("answer not in the list")
	}
	if want, ok := answerOf[action]; ok && n != want {
		return errors.New("answer not the one the action gives")
	}

	return nil
}

func validResponse(raw json.RawMessage, webhook bool, names Names) error {
	var m map[string]json.RawMessage
	if err := strictObject(raw, &m, "status", "contentType", "headers", "otherHeaders", "rateLimitHeaders",
		"retryAfter", "body", "bodyCut"); err != nil {
		return err
	}
	if webhook != isNull(m["status"]) {
		return errors.New("status must be null exactly for a webhook")
	}
	if !webhook {
		if _, err := integer(m["status"], 100, 599); err != nil {
			return fmt.Errorf("status: %w", err)
		}
	}
	ct, err := str(m["contentType"])
	if err != nil || ct != otherContentType && index(contentTypes, ct) < 0 {
		return errors.New("contentType not in the list")
	}
	var headers []string
	if err := validNames(m["headers"], headerNames, false); err != nil {
		return fmt.Errorf("headers: %w", err)
	}
	if json.Unmarshal(m["headers"], &headers) != nil || !slices.IsSorted(headers) {
		return errors.New("headers not sorted")
	}
	if _, err := integer(m["otherHeaders"], 0, maxOtherHeaders); err != nil {
		return fmt.Errorf("otherHeaders: %w", err)
	}
	for _, k := range []string{"rateLimitHeaders", "retryAfter", "bodyCut"} {
		if err := boolean(m[k]); err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
	}
	if err := validShape(m["body"], names); err != nil {
		return fmt.Errorf("body: %w", err)
	}

	return nil
}

// validExpected checks expected and gives whether it is an enum, and its
// path.
func validExpected(raw json.RawMessage, kind Kind, names Names) (enum bool, path string, err error) {
	var m map[string]json.RawMessage
	if err := object(raw, &m, []string{"path", "type"}, []string{"enum"}); err != nil {
		return false, "", err
	}
	if e, ok := m["enum"]; ok {
		if string(e) != "true" {
			return false, "", errors.New("enum present but not true")
		}
		enum = true
	}
	path, err = str(m["path"])
	if err != nil || !validPath(path, kind, names) {
		return false, "", errors.New("path not a path of names")
	}
	t, err := str(m["type"])
	if jt, ok := parseTypes(t); err != nil || !ok || !jt.single() {
		return false, "", errors.New("type not one type")
	}
	if kind == UnknownValue && (!enum || t != "string") {
		return false, "", errors.New("an unknown value must be of a string enum")
	}
	if kind == NewField && t != "object" {
		return false, "", errors.New("a new field must be in an object")
	}

	return enum, path, nil
}

// validGot checks got: the type, and for an unknown value its class and
// length, except that a sensitive field has neither and is always a string.
func validGot(raw json.RawMessage, kind Kind, enum bool, path string) error {
	var m map[string]json.RawMessage
	keys := []string{"type"}
	described := kind == UnknownValue && !sensitivePath(path)
	if described {
		keys = append(keys, "class", "length")
	}
	if err := strictObject(raw, &m, keys...); err != nil {
		return err
	}
	t, err := str(m["type"])
	if jt, ok := parseTypes(t); err != nil || !ok || !jt.single() {
		return errors.New("type not one type")
	}
	if sensitivePath(path) && t != String.String() {
		return errors.New("the type of a sensitive field")
	}
	if described {
		class, err := str(m["class"])
		if err != nil || !enum || index(enumClasses, class) < 0 {
			return errors.New("class not in the list")
		}
		if _, err := integer(m["length"], 0, maxEnumLength); err != nil {
			return fmt.Errorf("length: %w", err)
		}
	}

	return nil
}

// nameRe is a JSON name of the SDK's models.
var nameRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)

// validPath checks a path of the SDK's names joined by ".", with "[]"
// after a name, or alone at the start, for an array element. "?" is
// allowed only as the last segment of a new field's path, and a new
// field's path ends with it.
func validPath(p string, kind Kind, names Names) bool {
	if p == "" {
		return kind != NewField
	}
	if len(p) > 512 {
		return false
	}
	parts := strings.Split(p, ".")
	for i, part := range parts {
		base := part
		for strings.HasSuffix(base, elemSeg) {
			base = strings.TrimSuffix(base, elemSeg)
		}
		last := i == len(parts)-1
		switch {
		case base == unknownSeg:
			if !last || kind != NewField || base != part {
				return false
			}
		case base == "":
			if i != 0 || part == "" {
				return false
			}
		case !nameRe.MatchString(base) || !names.hasExact(base):
			return false
		}
	}

	return kind != NewField || parts[len(parts)-1] == unknownSeg
}

// maxValidDepth bounds the nesting validShape accepts; the writer cuts
// deeper shapes.
const maxValidDepth = maxShapeDepth + 2

// validShape checks a body shape: null, a type or a union of types as a
// string, an object of the SDK's names (or "?") to shapes, an array of
// at most one shape.
func validShape(raw json.RawMessage, names Names) error {
	if isNull(raw) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var walk func(depth int) error
	walk = func(depth int) error {
		if depth > maxValidDepth {
			return errors.New("nested too deep")
		}
		tok, err := dec.Token()
		if err != nil {
			return errors.New("not JSON")
		}
		switch v := tok.(type) {
		case string:
			if _, ok := parseTypes(v); !ok {
				return errors.New("a leaf that is not a type")
			}

			return nil
		case json.Delim:
			if v == '[' {
				for n := 0; dec.More(); n++ {
					if n > 0 {
						return errors.New("an array of more than one shape")
					}
					if err := walk(depth + 1); err != nil {
						return err
					}
				}
			} else {
				keys := map[string]bool{}
				for dec.More() {
					tok, err := dec.Token()
					if err != nil {
						return errors.New("not JSON")
					}
					k, _ := tok.(string)
					if k != unknownSeg && (!nameRe.MatchString(k) || !names.hasExact(k)) || keys[k] {
						return errors.New("a key that is not a name")
					}
					keys[k] = true
					if index(sensitiveNames, k) >= 0 {
						if tok, err := dec.Token(); err != nil || tok != String.String() {
							return errors.New("the type of a sensitive field")
						}

						continue
					}
					if err := walk(depth + 1); err != nil {
						return err
					}
				}
			}
			if _, err := dec.Token(); err != nil {
				return errors.New("not JSON")
			}

			return nil
		default:
			return errors.New("a leaf that is not a type")
		}
	}
	if err := walk(0); err != nil {
		return err
	}
	if _, err := dec.Token(); !isEOF(err) {
		return errors.New("data after the shape")
	}

	return nil
}
