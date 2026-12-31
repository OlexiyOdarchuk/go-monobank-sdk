// Package errcode finds the errCode in an answer with a success status: which
// answer is a refusal, and the code for the error of one that lacks a field.
// A call keeps what it needs for that in its context.
package errcode

import (
	"context"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
)

type key struct{}

// Answer is the answer of one call. Its methods work on nil, which is a call
// that keeps none.
type Answer struct {
	body []byte
	// open says that the answer has no required field.
	open bool
}

// Watch returns a context whose call keeps its answer for [Named]. A context
// that has it already stays as it is.
func Watch(ctx context.Context) context.Context {
	if ctx == nil || From(ctx) != nil {
		return ctx // net/http refuses a nil one
	}

	return context.WithValue(ctx, key{}, &Answer{})
}

// WithoutRequiredField is [Watch] for a call whose answer has no field that
// must be there: any errCode in it is a refusal.
func WithoutRequiredField(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	}

	return context.WithValue(ctx, key{}, &Answer{open: true})
}

// Without returns a context without the answer of this call, for a request that
// a hook makes from it.
func Without(ctx context.Context) context.Context {
	if ctx == nil || From(ctx) == nil {
		return ctx
	}

	return context.WithValue(ctx, key{}, (*Answer)(nil))
}

// From returns the answer that the call with ctx keeps, or nil.
func From(ctx context.Context) *Answer {
	if ctx == nil {
		return nil
	}
	a, _ := ctx.Value(key{}).(*Answer)

	return a
}

// Keep stores the body of the answer.
func (a *Answer) Keep(body []byte) {
	if a != nil {
		a.body = body
	}
}

// Refusal returns the errCode of body if that is a refusal, "" if not. An
// answer without data is one, see [lenient.Refusal].
func (a *Answer) Refusal(body []byte) string {
	if a != nil && a.open {
		return lenient.ErrCode(body)
	}

	return lenient.Refusal(body)
}

// Named is [In] for the answer that the call with ctx kept.
func Named(ctx context.Context, err error) error {
	if a := From(ctx); a != nil {
		return In(a.body, err)
	}

	return err
}

// In adds the errCode of body, if it has one, to the text of err, the error of
// an answer that cannot be used: the code tells why.
func In(body []byte, err error) error {
	if err == nil {
		return nil
	}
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
