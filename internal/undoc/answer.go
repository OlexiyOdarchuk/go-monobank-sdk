package undoc

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
)

// maxValues is how many unknown values of one answer are reported at once.
const maxValues = 4

// Answer is an answer of the bank, or a webhook delivery, that a hook looks
// at. Its methods build a report when there is something to report, and
// publish it. They run inside [Guard], and a behaviour this process has
// finished with is passed over before a report is built.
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
// at once. Values this process has finished with do not count, so the next
// answer brings the fifth. An empty string is not reported, one of spaces is.
//
// v has the names of the answer's body in its JSON tags: the response type
// itself, not a list taken out of it.
func (a Answer) Values(v any) {
	Guard(a.Logger, func() { a.values(thisProcess(), v) })
}

// Unparsed reports a body that did not decode, with the error of decoding
// it. An empty body, one over the size limit and one that was not read to
// its end are not reported: the hook does not call it for them.
func (a Answer) Unparsed(err error) {
	Guard(a.Logger, func() { a.unparsed(thisProcess(), err) })
}

// Status reports an error answer that [Endpoint.Unexpected] says is worth
// one.
func (a Answer) Status(e Endpoint, knownFormat bool) {
	Guard(a.Logger, func() { a.status(thisProcess(), e, knownFormat) })
}

func (a Answer) values(p process, v any) {
	plan := (*enumPlan)(nil)
	if t := reflect.TypeOf(v); t != nil {
		plan = a.Models.plan(t)
	}
	if plan == nil {
		return
	}
	type found struct {
		enum  reflect.Type
		path  Path
		value string
		key   answerKey
	}
	var (
		news []found
		s    *SeenParts
		here map[[2]string]struct{}
	)
	plan.walk(reflect.ValueOf(v), make([]string, 0, 16), func(enum reflect.Type, segs []string, value string) bool {
		path := Path{segs}.String()
		if a.Models.withheld(enum, path) {
			value = "" // all of them give one report
		}
		if _, ok := here[[2]string{path, value}]; ok {
			return true
		}
		if s == nil {
			parts := a.Seen()
			s, here = &parts, map[[2]string]struct{}{}
		}
		here[[2]string{path, value}] = struct{}{}
		if key := a.key(UnknownValue, s, path, value); !isDone(key) {
			news = append(news, found{enum, Path{slices.Clone(segs)}, value, key})
		}

		return len(news) < maxValues
	})
	for _, n := range news {
		hit := a.Models.EnumHit(n.enum, n.path, n.value, typeAt(s.Body, n.path.segs, n.value))
		a.publish(p, a.Models.UnknownValue(a.Where, a.Action, s.Seen(), hit), n.key)
	}
}

func (a Answer) unparsed(p process, err error) {
	s := a.Seen()
	place := placeOf(err)
	key := a.key(Unparsed, &s, place...)
	if len(place) > 0 && isDone(key) {
		return
	}
	a.publish(p, a.Models.Unparsed(a.Where, a.Action, s.Seen()), key)
}

func (a Answer) status(p process, e Endpoint, knownFormat bool) {
	s := a.Seen()
	key := a.key(UnexpectedStatus, &s, strconv.Itoa(s.Status), strconv.FormatBool(knownFormat), typeOf(s.Body).String())
	if isDone(key) || !e.Unexpected(s.Status, knownFormat, s.Body) {
		return
	}
	a.publish(p, a.Models.UnexpectedStatus(a.Where, a.Action, s.Seen()), key)
}

func (a Answer) publish(p process, rep *Report, key answerKey) {
	built.Add(1)
	finish(key, rep, publish(p, a.Logger, rep, a.Via))
}

// placeOf tells apart the errors of encoding/json that give different
// reports, or is nil for an error that does not say where it is. Only the
// type in Value is taken: a number may follow it.
func placeOf(err error) []string {
	if te, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		if te.Field == "" || te.Type == nil {
			return nil
		}
		got, _, _ := strings.Cut(te.Value, " ")

		return []string{te.Struct, te.Field, te.Type.String(), got}
	}
	if _, ok := errors.AsType[*json.SyntaxError](err); ok || errors.Is(err, io.ErrUnexpectedEOF) {
		return []string{"syntax"}
	}

	return nil
}

// answerKey names a behaviour before its report is built. It is a hash, so
// the set of them holds no value of an answer.
type answerKey [sha256.Size]byte

// key is the key of a behaviour told by parts. It has all that decides
// whether the report may be sent, since that is part of being done.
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

func isDone(key answerKey) bool {
	mu.Lock()
	defer mu.Unlock()
	_, ok := st.done[key]

	return ok
}

// finish marks key as done when nothing is left to do for rep: the warn was
// given, OnReport called, and the report sent or held by heldBy. What a
// limit dropped is not done, so it is built again. When the set is full, the
// reports are built as if there were none.
func finish(key answerKey, rep *Report, heldBy string) {
	sig := rep.Signature()
	mu.Lock()
	defer mu.Unlock()
	s := settings.Load() // under mu: Configure stores them and then forgets the keys
	switch _, warned := st.warned[warnKey(sig, rep.value)]; {
	case !warned, len(st.done) >= maxSeen:
		return
	case capturing != nil:
		if !has(st.called, sig) {
			return
		}
	case s != nil && (s.OnReport != nil && !has(st.called, sig) || s.Autoreport && heldBy == "" && !has(st.sent, sig)):
		return
	}
	if st.done == nil {
		st.done = map[answerKey]struct{}{}
	}
	st.done[key] = struct{}{}
}

// built counts the reports built here, for the tests.
var built atomic.Int64
