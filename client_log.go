package monobank

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// LogValue shows the client type and masked base addresses only.
func (c Client) LogValue() slog.Value {
	var base string
	if c.baseURL != nil {
		base = redact.URL(c.baseURL.String())
	}
	return slog.GroupValue(slog.String("type", "monobank.Client"), slog.String("baseURL", base))
}

// Format writes the same masked view as LogValue for every verb.
func (c Client) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, c.LogValue())
}

// LogValue implements [slog.LogValuer]: the limits and the number of the keys,
// which can be ids of accounts or users.
func (k *KeyedLimiter) LogValue() slog.Value {
	if k == nil {
		return slog.GroupValue()
	}
	k.mu.Lock()
	keys := len(k.limiters)
	k.mu.Unlock()

	return slog.GroupValue(
		slog.Duration("every", k.every),
		slog.Int("burst", k.burst),
		slog.Duration("idleTTL", k.idleTTL),
		slog.Int("keys", keys),
	)
}

// Format prints, for every verb, the masked view that [KeyedLimiter.LogValue]
// gives slog.
func (k *KeyedLimiter) Format(f fmt.State, verb rune) { redact.Format(f, verb, k.LogValue()) }
