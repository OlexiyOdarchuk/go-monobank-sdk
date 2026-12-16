package auth

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
)

const personalTokenHeader = "X-Token"

// ErrEmptyToken is returned by [Personal.SetAuth] when the Personal
// API token is empty. Returning the error at request time (rather
// than at construction) keeps [NewPersonal]'s signature unchanged
// while still preventing an unauthenticated request from going on
// the wire.
var ErrEmptyToken = errors.New("auth: Personal token is empty")

// Personal is the Authorizer that sends a Personal API token in the
// X-Token header.
//
// Printing a Personal with fmt, any verb, shows the same masked text
// as [Personal.LogValue]. The token is held behind a pointer, so a
// struct that keeps a Personal in an unexported field (where fmt does
// not call methods) prints an address rather than the token.
type Personal struct {
	token *string
}

// value returns the token, or "" for the zero Personal.
func (a Personal) value() string {
	if a.token == nil {
		return ""
	}

	return *a.token
}

// SetAuth adds the X-Token header to the request. A nil request is a
// no-op. An empty token surfaces as [ErrEmptyToken] — without this
// guard the SDK would happily send an empty X-Token, which Mono
// replies to with a generic 403, masking the real problem
// (forgotten/empty env var).
func (a Personal) SetAuth(r *http.Request) error {
	if r == nil {
		return nil
	}
	tok := a.value()
	if tok == "" {
		return ErrEmptyToken
	}
	r.Header.Set(personalTokenHeader, tok)
	return nil
}

// LogValue implements [slog.LogValuer] so the token does not leak
// into logs:
//
//	slog.Info("ready", "auth", auth.NewPersonal(tok))
//	// → ... auth=auth.Personal{token:***}
//
// Without it, slog would render the raw token as the struct's value.
func (a Personal) LogValue() slog.Value {
	return slog.StringValue(personalMasked)
}

const personalMasked = "auth.Personal{token:***}"

// String returns the masked form, without the token.
func (a Personal) String() string { return personalMasked }

// GoString returns the masked form, without the token.
func (a Personal) GoString() string { return personalMasked }

// Format prints the masked form for every verb.
func (a Personal) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, personalMasked) }

// NewPersonal builds an Authorizer for the given Personal API token.
// You can issue a token at https://api.monobank.ua/. An empty token
// is accepted at construction but rejected at request time with
// [ErrEmptyToken] — fail-fast on the request rather than at every
// place the token might be read from config.
func NewPersonal(token string) Personal { return Personal{token: &token} }
