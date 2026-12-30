package jar

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// LogValue shows the client type and masked base addresses only.
func (c Client) LogValue() slog.Value {
	return slog.GroupValue(slog.String("type", "jar.Client"),
		slog.String("apiBase", redact.URL(c.apiBase)),
		slog.String("sendBase", redact.URL(c.sendBase)))
}

// Format writes the same masked view as LogValue for every verb.
func (c Client) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, c.LogValue())
}
