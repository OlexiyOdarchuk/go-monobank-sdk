package undocopt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/relaycode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// Response is what the root client keeps of an answer.
type Response struct {
	Package func() *Package
	Logger  *slog.Logger
	// Method and Path are the request's, the path escaped and without that of
	// the base URL.
	Method, Path string
	Status       int
	// Parts gives the rest: the options, the attempt, the query, the headers
	// and the request's body. It is called only when there may be something to
	// report.
	Parts func(*Package) undoc.SeenParts
}

// Answer is the answer of one call, in which its client looks for
// undocumented behaviour. The root client fills it after each attempt and
// looks at what it decodes itself; a package that decodes an answer, or
// finds that a field is missing, tells it here. None of the methods changes
// anything for the call. Those of an Answer that was not filled, because the
// call failed before, do nothing.
type Answer struct {
	Response

	model reflect.Type
	body  []byte
	// good says that the body decoded and that nothing is missing in it.
	good bool
	// dropped are the optional fields that were left out.
	dropped []lenient.Left
}

type key struct{}

// Watch returns a context whose call keeps its answer in the [Answer].
func Watch(ctx context.Context) (context.Context, *Answer) {
	a := new(Answer)

	return With(ctx, a), a
}

// With puts a into ctx; nil takes it out. A nil ctx stays nil: net/http refuses
// it with an error.
func With(ctx context.Context, a *Answer) context.Context {
	if ctx == nil {
		return nil
	}

	return context.WithValue(ctx, key{}, a)
}

// From returns the Answer of [Watch], or nil.
func From(ctx context.Context) *Answer {
	if ctx == nil {
		return nil
	}
	a, _ := ctx.Value(key{}).(*Answer)

	return a
}

// Set keeps r in place of the answer of an earlier attempt.
func (a *Answer) Set(r Response) { *a = Answer{Response: r} }

// Decoded reports the values in v that their enums do not know, or why body
// did not decode into v. v is a pointer to the type that has the names of the
// body in its JSON tags. body is nil when it is not JSON.
//
// A body that breaks off is no behaviour of the API and is passed over. Do not
// call it for an empty one. A v of package lenient also gives the fields that
// were left out.
func (a *Answer) Decoded(v any, body []byte, err error) {
	if brokeOff(err) && !json.Valid(body) {
		return
	}
	read, isLenient := v.(lenientAnswer)
	if isLenient {
		v = read.Model()
	}
	a.model, a.body = reflect.TypeOf(v), body
	a.good = err == nil && len(body) > 0
	if repeated(err) {
		return
	}
	a.look(func(pkg *Package) {
		missing, isMissing := errors.AsType[interface {
			error
			MissingField() string
		}](err)
		field, _ := errors.AsType[undoc.FieldError](err)
		at, lost := "", false
		if field != nil {
			at, lost = field.FieldAt()
		}
		switch {
		case lost:
			a.answer(pkg, undoc.ReturnedDecodeError).Missing(at)
		case isMissing:
			a.answer(pkg, undoc.ReturnedDecodeError).Missing(missing.MissingField())
		case err != nil:
			a.answer(pkg, undoc.ReturnedDecodeError).Unparsed(err)
		case pkg.Models.Unknown(v):
			a.answer(pkg, undoc.DecodedAsUnknown).Values(v)
		}
	})
	if !isLenient || err != nil {
		return
	}
	a.dropped = read.Dropped()
}

// repeated reports whether err is for a field that came twice, for which a
// report has no form.
func repeated(err error) bool {
	_, ok := errors.AsType[lenient.RepeatedError](err)

	return ok
}

// lenientAnswer is what an answer was decoded into with optional fields left
// out: a [lenient.Answer], a list of package rowerr or a page of a statement.
type lenientAnswer interface {
	Model() any
	Dropped() []lenient.Left
}

// brokeOff reports whether err, of encoding/json, says that a body ends in the
// middle of a value.
func brokeOff(err error) bool {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	syntax, ok := errors.AsType[*json.SyntaxError](err)

	return ok && syntax.Error() == "unexpected end of JSON input"
}

// Missing gives the warn that the answer, already given to [Answer.Decoded],
// came without the field at path, and returns err. path is spelled as
// [undoc.Answer.Missing] says.
func (a *Answer) Missing(path string, err error) error {
	a.good = false
	if repeated(err) {
		return err
	}
	at := slices.IndexFunc(a.dropped, func(f lenient.Left) bool { return f.At() == path })
	a.look(func(pkg *Package) {
		if at >= 0 { // it came, but could not be read
			a.answer(pkg, undoc.ReturnedDecodeError).Unparsed(unreadable(path))
		} else {
			a.answer(pkg, undoc.ReturnedDecodeError).Missing(path)
		}
	})

	return err
}

// Rows gives the warn for err, the error of rows that the call left out of an
// answer already given to [Answer.Decoded], and returns err, which may be nil.
func (a *Answer) Rows(err error) error {
	if err == nil {
		return nil
	}
	a.good = false
	if repeated(err) {
		return err
	}
	a.look(func(pkg *Package) {
		at, missing := "", false
		if field, ok := errors.AsType[undoc.FieldError](err); ok {
			at, missing = field.FieldAt()
		}
		if missing {
			a.answer(pkg, undoc.ReturnedDecodeError).Missing(at)
		} else {
			a.answer(pkg, undoc.ReturnedDecodeError).Unparsed(err)
		}
	})

	return err
}

// unreadable is an error of the field at a path.
type unreadable string

func (e unreadable) Error() string { return "the field " + string(e) + " cannot be read" }

// FieldAt is for [undoc.FieldError].
func (e unreadable) FieldAt() (path string, missing bool) { return string(e), false }

// Currencies adds the currency codes at paths, spelled as "cancelList[].ccy",
// that the call read as no currency to the fields that were left out. outside
// says which values are such, see package ccy. A path that the type of the answer
// does not have is passed over. Call it after [Answer.Decoded].
func (a *Answer) Currencies(outside func(json.RawMessage) bool, paths ...string) {
	if !a.good {
		return
	}
	a.look(func(pkg *Package) {
		for _, path := range paths {
			segs := strings.Split(strings.ReplaceAll(path, "[]", ".[]"), ".")
			if raw := firstAt(a.body, segs, outside); raw != nil && pkg.Models.Has(a.model, segs) {
				a.dropped = append(a.dropped, lenient.Left{Path: segs, Raw: raw})
			}
		}
	})
}

// firstAt returns the first value at path in body for which match is true, nil
// if there is none. One is enough: a report is about a place, not about a row.
func firstAt(body json.RawMessage, path []string, match func(json.RawMessage) bool) json.RawMessage {
	if len(path) == 0 {
		if match(body) {
			return body
		}

		return nil
	}
	if path[0] == "[]" {
		var rows []json.RawMessage
		_ = json.Unmarshal(body, &rows)
		for _, row := range rows {
			if raw := firstAt(row, path[1:], match); raw != nil {
				return raw
			}
		}

		return nil
	}
	var members map[string]json.RawMessage
	_ = json.Unmarshal(body, &members)
	for name, value := range members {
		if strings.EqualFold(name, path[0]) { // as encoding/json reads it
			return firstAt(value, path[1:], match)
		}
	}

	return nil
}

// Done reports the optional fields that were left out, and looks for keys of
// the answer that the model does not have. Every call that keeps an Answer
// defers it: only at its end is it known that the call takes the answer. One
// that did not decode or lacks a field is not looked at.
func (a *Answer) Done() {
	if a == nil || !a.good {
		return
	}
	a.good = false
	if len(a.dropped) > 0 {
		a.look(func(pkg *Package) { a.answer(pkg, undoc.DecodedAsUnknown).Unread(a.dropped) })
	}
	if !undoc.Looks() {
		return
	}
	a.look(func(pkg *Package) { a.answer(pkg, undoc.DecodedAsUnknown).NewFields(a.model, a.body) })
}

// Drop says that the call does not take the answer for a reason that is neither
// an error of [Answer.Decoded] nor a missing field.
func (a *Answer) Drop() { a.good = false }

// Refused reports an answer with a status the call did not expect, when the
// API does not document it. known says that body is an error of the API. An
// error of a webhook relay is documented, so it is passed over when the
// application gave the client of the personal API, which a relay serves, its
// base URL.
func (a *Answer) Refused(body []byte, known bool) {
	a.body = body
	a.look(func(pkg *Package) {
		if pkg.KnownError != nil {
			known = pkg.KnownError(body)
		}
		if e := undoc.EndpointOf(pkg.Client, a.Method, a.Path); e.Unexpected(a.Status, known, body) &&
			!(pkg.Client == undoc.ClientPersonal && relaycode.Error(body) && a.Parts(pkg).Options&undoc.OptBaseURL != 0) {
			a.answer(pkg, undoc.ReturnedAPIError).Status(e, known)
		}
	})
}

func (a *Answer) look(f func(*Package)) {
	if a.Package != nil {
		undoc.Guard(a.Logger, func() { f(a.Package()) })
	}
}

func (a *Answer) answer(pkg *Package, action undoc.Action) undoc.Answer {
	where := undoc.EndpointOf(pkg.Client, a.Method, a.Path).Where()

	return undoc.Answer{
		Logger: a.Logger, Where: where, Action: action, Models: pkg.Models,
		Seen: func() undoc.SeenParts {
			s := a.Parts(pkg)
			s.Client, s.Status, s.BodyType, s.Body = pkg.Client, a.Status, a.model, a.body
			s.RequestType = pkg.Requests[where.String()]

			return s
		},
	}
}
