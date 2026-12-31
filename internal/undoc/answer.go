package undoc

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
)

// maxValues is how many unknown values of one answer are reported at once,
// and maxLooked how many different ones are looked at, new or not.
const (
	maxValues = 4
	maxLooked = 256
)

// Answer is an answer of the bank, or a webhook delivery, that a hook looks
// at. Its methods build a report when there is something to report, and
// publish it. They run inside [Guard], and a behaviour whose report has
// nothing left to do, or cannot do it now, is passed over before a report is
// built.
type Answer struct {
	// Logger is that of the client, or nil, and Via as for [Publish].
	Logger *slog.Logger
	Via    Via
	Where  Where
	Action Action
	// Models describes the types of the package that reads the answer.
	Models *Registry
	// Seen gives the rest. It is called only when it is needed.
	Seen func() SeenParts
}

// Values reports the values in v, what the answer was decoded into, that
// their enums do not know: one report for each path and value, at most four
// at once. Values that are passed over do not count, so the next answer
// brings the fifth, but only the first 256 of them all are looked at. An
// empty string is not reported, one of spaces is.
//
// v has the names of the answer's body in its JSON tags: the response type
// itself, not a list taken out of it.
func (a Answer) Values(v any) {
	Guard(a.Logger, func() { a.values(thisProcess(), v) })
}

// FieldError is an error of a package that knows which field of an answer the
// call could not use. path is spelled as for [Answer.Missing], but with the
// position of an element, such as "list[2].amount"; "" when it is no single
// field. missing says that the field did not come.
type FieldError interface {
	error
	FieldAt() (path string, missing bool)
}

// Unparsed reports a body that did not decode, with the error of decoding
// it. With a [FieldError] the report is about its field. An empty body, one
// over the size limit and one that was not read to its end are not reported:
// the hook does not call it for them.
func (a Answer) Unparsed(err error) {
	Guard(a.Logger, func() { a.unparsed(thisProcess(), err) })
}

// Missing gives the warn for an answer without the field at path, which the
// call was made for; "null" and blank count as missing too. path has the
// names of the model, with "[]" for an element of a list. A report has no
// place for it, so neither OnReport nor the report server gets one.
func (a Answer) Missing(path string) {
	Guard(a.Logger, func() { a.missing(thisProcess(), withoutPositions(path)) })
}

// Status reports an error answer that [Endpoint.Unexpected] says is worth
// one.
func (a Answer) Status(e Endpoint, knownFormat bool) {
	Guard(a.Logger, func() { a.status(thisProcess(), e, knownFormat) })
}

// Unread reports optional fields that came as another JSON type than the model
// has, which the call reads as absent: one report for each path and type, at
// most four at once. The kind is that of an unknown value, as in monobank-rs,
// and the value is never shown.
func (a Answer) Unread(fields []lenient.Field) {
	Guard(a.Logger, func() { a.unread(thisProcess(), fields) })
}

func (a Answer) unread(p process, fields []lenient.Field) {
	s := a.Seen()
	reported := map[answerKey]bool{}
	for _, f := range fields {
		if len(reported) == maxValues {
			return
		}
		path := Path{f.Path}.shown()
		hit := newEnumHit(path, textOf(f.Raw), typeOf(f.Raw))
		if !hit.withheld {
			hit.value = unknownSeg
		}
		key := a.key(UnknownValue, &s, "unread", path.String(), hit.got.String())
		if reported[key] || passOver(p, key) {
			continue
		}
		reported[key] = true
		a.publish(p, a.Models.UnknownValue(a.Where, a.Action, s.Seen(), hit), key)
	}
}

func (a Answer) values(p process, v any) {
	if news, s := a.look(p, v); len(news) > 0 {
		a.Seen = func() SeenParts { return *s }
		a.report(p, news)
	}
}

// Unknown reports whether v has a value that its enum does not know. An
// answer without one, as nearly all are, costs only this.
func (r *Registry) Unknown(v any) bool {
	return v != nil && !r.plan(reflect.TypeOf(v)).walk(reflect.ValueOf(v), make([]string, 0, 16),
		func(reflect.Type, []string, string) bool { return false })
}

// found is an unknown value of an answer. value is "" when nothing may be
// said about it.
type found struct {
	enum  reflect.Type
	path  Path
	value string
	key   answerKey
}

// look gives the unknown values of v that are not passed over, at most
// maxValues, and the parts of the answer if there was one to look at.
func (a Answer) look(p process, v any) (news []found, s *SeenParts) {
	plan := (*enumPlan)(nil)
	if t := reflect.TypeOf(v); t != nil {
		plan = a.Models.plan(t)
	}
	if plan == nil {
		return nil, nil
	}
	var here map[[2]string]struct{}
	plan.walk(reflect.ValueOf(v), make([]string, 0, 16), func(enum reflect.Type, segs []string, value string) bool {
		segs = Path{segs}.shown().segs
		path := Path{segs}.String()
		at := [2]string{path, value}
		if _, ok := here[at]; ok {
			return true
		}
		if s == nil {
			parts := a.Seen()
			s, here = &parts, map[[2]string]struct{}{}
		}
		here[at] = struct{}{}
		if a.Models.withheld(enum, path) {
			value = "" // all of them give one report
		}
		key := a.key(UnknownValue, s, path, value)
		again := slices.ContainsFunc(news, func(n found) bool { return n.key == key })
		if !again && !passOver(p, key) {
			news = append(news, found{enum, Path{slices.Clone(segs)}, value, key})
		}

		return len(news) < maxValues && len(here) < maxLooked
	})

	return news, s
}

// report builds and publishes a report for each of news.
func (a Answer) report(p process, news []found) {
	s := a.Seen()
	for _, n := range news {
		hit := a.Models.EnumHit(n.enum, n.path, n.value, typeAt(s.Body, n.path.segs, n.value))
		a.publish(p, a.Models.UnknownValue(a.Where, a.Action, s.Seen(), hit), n.key)
	}
}

func (a Answer) unparsed(p process, err error) {
	s := a.Seen()
	if fe, ok := errors.AsType[FieldError](err); ok {
		if path, _ := fe.FieldAt(); path != "" {
			// The type that came is not in the key: finding it reads the body.
			key := a.key(Unparsed, &s, "at", withoutPositions(path))
			if !passOver(p, key) {
				a.publish(p, a.Models.unparsedAt(a.Where, a.Action, s.Seen(), path), key)
			}

			return
		}
	}
	at := a.Models.placeOf(err, s.BodyType)
	key, unplaced := a.key(Unparsed, &s, at.parts...), a.key(Unparsed, &s)
	if at.parts != nil && passOver(p, key) {
		return
	}
	if (at.parts == nil || isElsewhere(key)) && !due(unplaced, p.now) {
		return
	}
	rep := a.Models.Unparsed(a.Where, a.Action, s.Seen())
	if at.parts != nil && rep.path.fields() != at.field {
		// The report is about another field than the error. The next one with
		// this error may be about the error's own.
		remember(key, behaviour{elsewhere: true})
		due(unplaced, p.now)
		key = unplaced
	}
	if key == unplaced {
		built.Add(1)
		publish(p, a.Logger, rep, a.Via)

		return
	}
	a.publish(p, rep, key)
}

func (a Answer) status(p process, e Endpoint, knownFormat bool) {
	s := a.Seen()
	key := a.key(UnexpectedStatus, &s, strconv.Itoa(s.Status), strconv.FormatBool(knownFormat), typeOf(s.Body).String())
	if !e.Unexpected(s.Status, knownFormat, s.Body) || passOver(p, key) {
		return
	}
	a.publish(p, a.Models.UnexpectedStatus(a.Where, a.Action, s.Seen()), key)
}

func (a Answer) missing(p process, path string) {
	s := a.Seen()
	key := a.key(Unparsed, &s, "missing", path)
	if b, ok := recall(key); ok && !pending(b.sig, b.value, p.now, Settings{}).warn || !ok && !room(p.now) {
		return
	}
	a.publish(p, a.Models.missing(a.Where, a.Action, s.Seen(), path), key)
}

func (a Answer) publish(p process, rep *Report, key answerKey) {
	built.Add(1)
	heldBy := publish(p, a.Logger, rep, a.Via)
	remember(key, behaviour{sig: rep.Signature(), value: rep.value, held: heldBy != ""})
}

// place is where a decoding error says it is.
type place struct {
	// field is the path of the field, without the lists on the way.
	field string
	// parts tell apart the errors that give different reports; nil when the
	// error does not say where it is.
	parts []string
}

// placeOf reads the place out of an error of encoding/json that decoded into
// t. Its Field may have more than names: since Go 1.27 the position in a list
// and the key in a map, which are data, so only a path of the model's own
// fields is a place. Only the type in Value is taken: a number may follow it.
func (r *Registry) placeOf(err error, t reflect.Type) place {
	te, ok := errors.AsType[*json.UnmarshalTypeError](err)
	if !ok || te.Type == nil || t == nil {
		return place{}
	}
	var names []string
	n := r.schema(t)
	for seg := range strings.SplitSeq(te.Field, ".") {
		if n.kind == listNode && strings.Trim(seg, "0123456789") == "" {
			n = n.elem

			continue
		}
		for n.kind == listNode { // Go 1.26 leaves the position out
			n = n.elem
		}
		i, ok := n.lookup(seg)
		if !ok {
			return place{}
		}
		names, n = append(names, n.fields[i].name), n.fields[i].node
	}
	field := strings.Join(names, ".")
	got, _, _ := strings.Cut(te.Value, " ")

	return place{field, []string{field, te.Type.String(), got}}
}

// fields is the path without its lists, as encoding/json names a field.
func (p Path) fields() string {
	return strings.Join(slices.DeleteFunc(slices.Clone(p.segs), func(s string) bool { return s == elemSeg }), ".")
}

// answerKey names a behaviour before its report is built. It is a hash, so
// it holds no value of an answer.
type answerKey [sha256.Size]byte

// key is the key of a behaviour told by parts. It has all that decides
// whether the report may be sent: the options and where the keys come from.
//
// It is coarser than the report's signature in two places. The JSON type a
// value or a number came as is known only from the body, so "7" and then 7,
// or 5 and then 5.5 in a text field, are one behaviour here, and only the
// first is reported. And an error names one field: once that field was
// reported, a second one that is wrong in the same bodies is seen only when
// it comes alone.
func (a Answer) key(kind Kind, s *SeenParts, parts ...string) answerKey {
	b := make([]byte, 0, 256)
	for _, part := range append([]string{
		kind.String(), a.Where.String(), a.Action.String(), s.Client.String(),
		strconv.FormatUint(uint64(s.Options), 10), strconv.FormatUint(uint64(a.Via.Options), 10),
		strconv.FormatBool(a.Via.KeysFromBank),
	}, parts...) {
		b = strconv.AppendInt(b, int64(len(part)), 10)
		b = append(b, ':')
		b = append(b, part...)
	}

	return sha256.Sum256(b)
}

// behaviour is what the process remembers of a report it built, so as not to
// build the next one for nothing.
type behaviour struct {
	// sig and value are the report's signature and the value its warn shows.
	sig, value string
	// held is set when the report is not to be sent.
	held bool
	// elsewhere is set for a decoding error whose report was about another
	// field; the rest is then empty.
	elsewhere bool
	// built is when the last report without a place was built.
	built time.Time
}

// remember keeps b under key, if there is room.
func remember(key answerKey, b behaviour) {
	mu.Lock()
	defer mu.Unlock()
	if _, ok := st.behaviours[key]; !ok && len(st.behaviours) >= maxSeen {
		return
	}
	if st.behaviours == nil {
		st.behaviours = map[answerKey]behaviour{}
	}
	st.behaviours[key] = b
}

func recall(key answerKey) (behaviour, bool) {
	mu.Lock()
	defer mu.Unlock()
	b, ok := st.behaviours[key]

	return b, ok
}

// passOver reports whether building the report of key again would bring
// nothing now: it was warned about, and there is nothing to send or to call,
// the hour is full, or no slot is free. What a limit held back is thus built
// again when it can go.
func passOver(p process, key answerKey) bool {
	b, ok := recall(key)
	if !ok {
		return !room(p.now)
	}
	todo := pending(b.sig, b.value, p.now, Current())
	if todo.warn {
		return false
	}

	return !todo.call && (!todo.send || b.held) || len(slots) == cap(slots)
}

func isElsewhere(key answerKey) bool {
	b, _ := recall(key)

	return b.elsewhere
}

// unplacedEvery is how often a report is built for errors that do not say
// where they are: each may hide another behaviour, and building one can take
// tens of milliseconds.
const unplacedEvery = time.Minute

// due reports whether a report of key may be built at now, and counts it as
// built if so.
func due(key answerKey, now time.Time) bool {
	b, ok := recall(key)
	if !ok && !room(now) || ok && within(b.built, now, unplacedEvery) {
		return false
	}
	remember(key, behaviour{built: now})

	return true
}

// room reports whether a report of a behaviour that is not remembered may be
// built at now. When no more can be remembered, that is once in
// [unplacedEvery] for all of them together, and the call counts as that one.
func room(now time.Time) bool {
	mu.Lock()
	defer mu.Unlock()
	if len(st.behaviours) < maxSeen {
		return true
	}
	if within(st.crowded, now, unplacedEvery) {
		return false
	}
	st.crowded = now

	return true
}

// built counts the reports built here, for the tests.
var built atomic.Int64
