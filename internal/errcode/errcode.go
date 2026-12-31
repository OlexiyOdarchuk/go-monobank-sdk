// Package errcode decides which answer with a success status is an error for its
// errCode. By default any is: a method that dropped the code would call a
// refusal a success. The exceptions are the answers of which the code is data.
package errcode

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
)

type key struct{}

type mark int

const (
	strict mark = iota + 1
	data
)

func with(ctx context.Context, m mark) context.Context {
	if ctx == nil {
		return nil // net/http refuses it
	}

	return context.WithValue(ctx, key{}, m)
}

func of(ctx context.Context) mark {
	if ctx == nil {
		return 0
	}
	m, _ := ctx.Value(key{}).(mark)

	return m
}

// Data marks a call whose answer has the errCode as data: the code of a failed
// payment. [Strict] then changes nothing.
func Data(ctx context.Context) context.Context { return with(ctx, data) }

// Strict marks a call of the SDK for which any errCode is an error, whatever
// stands beside it.
func Strict(ctx context.Context) context.Context {
	if of(ctx) == data {
		return ctx
	}

	return with(ctx, strict)
}

// IsStrict reports whether ctx is marked by [Strict].
func IsStrict(ctx context.Context) bool { return of(ctx) == strict }

// IsMarked reports whether ctx has a mark of this package.
func IsMarked(ctx context.Context) bool { return of(ctx) != 0 }

// Without takes the mark away, for a request that a hook makes with ctx.
func Without(ctx context.Context) context.Context { return with(ctx, 0) }

// Refusal returns the errCode of body if that makes the answer an error, "" if
// not. Of a call that is not strict it does so only without data beside it, see
// [lenient.Refusal].
func Refusal(body []byte, strict bool) string {
	if strict {
		return lenient.ErrCode(body)
	}

	return lenient.Refusal(body)
}

// Shown reports whether v, which a JSON object is decoded into, can show its
// errCode to the caller.
func Shown(v any) bool {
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
			return hasCode(at.Type())
		default:
			return false
		}
	}

	return false
}

// hasCode reports whether encoding/json finds a field for the errCode in the
// struct t. It is asked itself, on a new value: which field of an embedded
// struct counts is not a simple rule.
func hasCode(t reflect.Type) bool {
	dec := json.NewDecoder(strings.NewReader(`{"errCode":null}`))
	dec.DisallowUnknownFields()
	err := dec.Decode(reflect.New(t).Interface())

	return err == nil || !strings.Contains(err.Error(), "unknown field")
}

// In adds the errCode of body, if it has one, to the text of err, the error of
// an answer that cannot be decoded: the code tells why.
func In(body []byte, err error) error {
	code := lenient.ErrCode(body)
	if code == "" {
		return err
	}

	return &named{err: err, code: banktext.Escape(banktext.Code(code))}
}

type named struct {
	err  error
	code string
}

func (e *named) Error() string { return e.err.Error() + ", but errCode " + e.code }

func (e *named) Unwrap() error { return e.err }
