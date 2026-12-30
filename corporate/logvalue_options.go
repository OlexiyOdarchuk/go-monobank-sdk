package corporate

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// LogValue implements [slog.LogValuer]. A sendId is the address of a
// client's jar, so the list is reduced to its length.
func (o AuthOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("sendIds", len(o.SendIDs)),
		slog.Bool("disableDeeplink", o.DisableDeeplink),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [AuthOptions.LogValue] gives slog.
func (o AuthOptions) Format(f fmt.State, verb rune) { redact.Format(f, verb, o.LogValue()) }
