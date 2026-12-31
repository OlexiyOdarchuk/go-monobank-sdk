package auth

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
)

const personalTokenHeader = "X-Token"

// ErrEmptyToken is returned by [Personal.SetAuth], and by the clients of
// packages business and acquiring, when the API token is empty or only
// spaces. Returning the error at request time (rather
// than at construction) keeps [NewPersonal]'s signature unchanged
// while still preventing an unauthenticated request from going on
// the wire.
var ErrEmptyToken = errors.New("auth: the API token is empty")

// ErrInvalidToken is returned where [ErrEmptyToken] is, when the token has
// a space at either end, as one read from a file with its line break does,
// or a character that a header cannot carry: anything other than visible
// ASCII, inner spaces and tabs. The error text does not repeat the token.
var ErrInvalidToken = errors.New("auth: invalid API token")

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
// no-op. An empty or blank token surfaces as [ErrEmptyToken], and one that
// cannot be a token as [ErrInvalidToken] — without this guard Mono replies
// with a generic 403, masking the real problem (forgotten/empty env var).
func (a Personal) SetAuth(r *http.Request) error {
	if r == nil {
		return nil
	}
	tok := a.value()
	if err := checkToken(tok); err != nil {
		return err
	}
	r.Header.Set(personalTokenHeader, tok)
	return nil
}

// checkToken refuses what cannot be a token, without repeating it.
func checkToken(token string) error {
	trimmed := strings.TrimSpace(token)
	switch {
	case trimmed == "":
		return ErrEmptyToken
	case trimmed != token:
		return fmt.Errorf("%w: it starts or ends with a space or a line break", ErrInvalidToken)
	case strings.ContainsFunc(token, func(r rune) bool { return (r < ' ' && r != '\t') || r > '~' }):
		return fmt.Errorf("%w: it has a character that a header cannot carry", ErrInvalidToken)
	}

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
// You can issue a token at https://api.monobank.ua/. An empty or invalid
// token is accepted at construction but rejected at request time with
// [ErrEmptyToken] or [ErrInvalidToken] — fail-fast on the request rather than at every
// place the token might be read from config.
func NewPersonal(token string) Personal { return Personal{token: &token} }
