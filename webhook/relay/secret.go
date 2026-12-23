package relay

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// Secret holds a credential of the relay: the admin secret
// ([APIOptions.AdminSecret]) or a relay key when it is issued
// ([IssuedKey.Key]).
//
// fmt and slog print *** for it, or nothing when it is empty, so a
// missing setting stays visible. Where fmt cannot call methods (a value in
// an unexported field of another struct) it prints the fields instead, and
// the secret, kept behind a pointer, shows as an address. A program that
// reads fields through reflection can still read it. [Secret.Reveal]
// returns the value: call it where the secret is handed over, never where
// it could be logged. Compare secrets by Reveal, not with ==, which
// compares the pointer.
type Secret struct {
	// s is behind a pointer for the reason above; nil in the zero value.
	s *string
}

// NewSecret returns a Secret holding s.
func NewSecret(s string) Secret { return Secret{s: &s} }

// Reveal returns the secret; it is empty for the zero Secret.
func (s Secret) Reveal() string {
	if s.s == nil {
		return ""
	}

	return *s.s
}

// String returns *** for a secret that is set, and "" for an empty one.
func (s Secret) String() string { return redact.Secret(s.Reveal()) }

// LogValue implements [slog.LogValuer]: the same masked text as
// [Secret.String].
func (s Secret) LogValue() slog.Value { return slog.StringValue(s.String()) }

// Format prints, for every verb, the masked text of [Secret.String].
func (s Secret) Format(f fmt.State, verb rune) { redact.Format(f, verb, s.LogValue()) }
