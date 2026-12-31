// Package errcode decides which answer with a success status is an error for its
// errCode. By default any is: a method that dropped the code would call a
// refusal a success. The exceptions are the answers of which the code is data.
package errcode

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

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
	t := reflect.TypeOf(v)
	for t != nil {
		if t.Implements(reflect.TypeFor[json.Unmarshaler]()) {
			return true
		}
		if t.Kind() != reflect.Pointer {
			break
		}
		t = t.Elem()
	}
	if t == nil {
		return false
	}
	if t.Kind() == reflect.Interface || t.Kind() == reflect.Map {
		return true
	}
	if t.Kind() != reflect.Struct {
		return false
	}
	for _, f := range reflect.VisibleFields(t) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" {
			name = f.Name
		}
		if f.IsExported() && strings.EqualFold(name, "errCode") {
			return true
		}
	}

	return false
}
