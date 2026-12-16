package webhook

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// LogValue implements [slog.LogValuer]. slog does not consult the
// LogValue of a nested field, so the event masks itself as a whole:
// the transaction goes through [bank.Transaction.LogValue].
func (r Response) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("type", r.Type),
		slog.Any("data", r.Data),
	)
}

// Format prints, for every verb, the masked view that
// [Response.LogValue] gives slog.
func (r Response) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The account id is hidden, as
// the SDK hides it in request logs and errors.
func (d Data) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("account", redact.Secret(d.AccountID)),
		slog.Any("statementItem", d.Transaction),
	)
}

// Format prints, for every verb, the masked view that
// [Data.LogValue] gives slog.
func (d Data) Format(f fmt.State, verb rune) { redact.Format(f, verb, d.LogValue()) }
