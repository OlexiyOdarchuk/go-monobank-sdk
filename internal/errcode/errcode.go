// Package errcode decides which answer with a success status is an error for its
// errCode, errorCode or errorDescription. By default any is: a method that
// dropped it would call a refusal a success. The exceptions are the answers of
// which the errCode is data.
package errcode

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
)

type key struct{}

// Mark is what a package says of the answer of a call. The zero Mark is that of
// an application's own call.
type Mark int

const (
	strict Mark = iota + 1
	data
)

func with(ctx context.Context, m Mark) context.Context {
	if ctx == nil {
		return nil // net/http refuses it
	}

	return context.WithValue(ctx, key{}, m)
}

// Of returns the mark of ctx.
func Of(ctx context.Context) Mark {
	if ctx == nil {
		return 0
	}
	m, _ := ctx.Value(key{}).(Mark)

	return m
}

// invoiceID is the field that the errCode is data beside, see [Data].
const invoiceID = "invoiceId"

// Data marks a call whose answer has the errCode as data: the code of the failed
// payment of an invoice. It is an error there without the invoiceId, and, when it
// came twice, with nothing beside it but what describes an error. The other
// fields are an error there too. [Strict] then changes nothing.
func Data(ctx context.Context) context.Context { return with(ctx, data) }

// DataBeside reports whether body, a refusal that a call marked with [Data] got,
// has anything beside what describes an error: a state that the caller can read.
func DataBeside(ctx context.Context, body []byte) bool {
	return Of(ctx) == data && !lenient.Refusal(body, "message")
}

// Strict marks a call of the SDK for which any of the fields is an error,
// whatever stands beside it.
func Strict(ctx context.Context) context.Context {
	if Of(ctx) == data {
		return ctx
	}

	return with(ctx, strict)
}

// IsMarked reports whether ctx has a mark of this package.
func IsMarked(ctx context.Context) bool { return Of(ctx) != 0 }

// Without takes the mark away, for a request that a hook makes with ctx.
func Without(ctx context.Context) context.Context { return with(ctx, 0) }

// Unneeded is what an answer is read into of which the call needs nothing: an
// empty body is no error then, and any one JSON value will do. The client goes
// by the type, so an error that something else gave the call is never taken for
// an empty body.
type Unneeded struct{}

// UnmarshalJSON takes any value.
func (*Unneeded) UnmarshalJSON([]byte) error { return nil }

// Refused reports whether body, the answer to a call with the mark m that is
// read into v, is an error for one of the fields. A field that the caller can
// read in v is one only without data beside it, see [lenient.Refusal]. success
// says that the status is a 2xx: an error status that the caller expects is the
// caller's to read, and a field there no surprise.
func (m Mark) Refused(body []byte, v any, success bool) bool {
	if !success || m == 0 && isRaw(v) {
		return lenient.Refusal(body)
	}
	kept := false
	for name := range lenient.ReadFailure(body).Fields {
		if !m.keeps(v, name) {
			return true
		}
		kept = true
	}

	if m == data {
		return kept && (lenient.CodeWithout(body, invoiceID) || lenient.Refusal(body, "message"))
	}

	return kept && lenient.Refusal(body)
}

// keeps reports whether the caller can read the field name of the answer.
func (m Mark) keeps(v any, name string) bool {
	switch m {
	case strict:
		return false
	case data:
		return name == "errCode"
	default:
		return isRaw(v) || v != nil && Shown(v, name)
	}
}

// isRaw reports whether v gets the body as it came.
func isRaw(v any) bool {
	switch v.(type) {
	case *[]byte, io.Writer:
		return true
	default:
		return false
	}
}

// Shown reports whether v, which a JSON object is decoded into, can show the
// field name of it to the caller.
func Shown(v any, name string) bool {
	// encoding/json goes on through the pointers like this; the end is for a
	// pointer to itself.
	at := reflect.ValueOf(v)
	for range 100 {
		if !at.IsValid() {
			return false
		}
		if at.Type().Implements(reflect.TypeFor[json.Unmarshaler]()) {
			return true
		}
		switch at.Kind() {
		case reflect.Pointer:
			if at.IsNil() {
				at = reflect.New(at.Type().Elem())
			}
			at = at.Elem()
		case reflect.Interface:
			// It decodes into a pointer that is there already.
			if at.Elem().Kind() != reflect.Pointer || at.Elem().IsNil() {
				return true
			}
			at = at.Elem()
		case reflect.Map:
			return true
		case reflect.Struct:
			return hasField(at.Type(), name)
		default:
			return false
		}
	}

	return false
}

// hasField reports whether encoding/json finds a field for name in the
// struct t. It is asked itself, on a new value: which field of an embedded
// struct counts is not a simple rule.
func hasField(t reflect.Type, name string) bool {
	dec := json.NewDecoder(strings.NewReader(`{"` + name + `":null}`))
	dec.DisallowUnknownFields()
	err := dec.Decode(reflect.New(t).Interface())

	return err == nil || !strings.Contains(err.Error(), "unknown field")
}

// In adds what body says of an error, if it does, to the text of err, the error
// of an answer that cannot be decoded: that tells why.
func In(body []byte, err error) error {
	said := lenient.ReadFailure(body).String()
	if said == "" {
		return err
	}

	return &named{err: err, said: said}
}

type named struct {
	err  error
	said string
}

func (e *named) Error() string { return e.err.Error() + ", but " + e.said }

func (e *named) Unwrap() error { return e.err }
