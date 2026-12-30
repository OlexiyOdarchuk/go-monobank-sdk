package openbanking

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// LogValue shows the client type and masked base addresses only.
func (c Client) LogValue() slog.Value {
	return slog.GroupValue(slog.String("type", "openbanking.Client"), slog.Attr{Key: "http", Value: c.c.LogValue()})
}

// Format writes the same masked view as LogValue for every verb.
func (c Client) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, c.LogValue())
}
