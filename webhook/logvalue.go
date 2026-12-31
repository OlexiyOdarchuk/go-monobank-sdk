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

// LogValue implements [slog.LogValuer]. The ids of the accounts are reduced to
// their number, and a function or a deduper to whether it is set.
func (o Options) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("keysSet", o.Keys != nil),
		slog.Bool("onEventSet", o.OnEvent != nil),
		slog.Int("accounts", len(o.Accounts)),
		slog.Bool("onOtherAccountSet", o.OnOtherAccount != nil),
		slog.Bool("onUnknownEventSet", o.OnUnknownEvent != nil),
		slog.Bool("onUnknownTypeSet", o.OnUnknownType != nil),
		slog.Bool("onPaymentSet", o.OnPayment != nil),
		slog.Bool("onUnparsedSet", o.OnUnparsed != nil),
		slog.Bool("onErrorSet", o.OnError != nil),
		slog.Bool("relaySet", o.Relay != nil),
		slog.Duration("bodyTimeout", o.BodyTimeout),
		slog.Duration("eventTimeout", o.EventTimeout),
		slog.Duration("maxEventAge", o.MaxEventAge),
		slog.Int64("maxBodyBytes", o.MaxBodyBytes),
		slog.Bool("dedupSet", o.Dedup != nil),
		slog.Bool("dedupContextSet", o.DedupContext != nil),
		slog.Bool("dedupClaimSet", o.DedupClaim != nil),
		slog.Bool("dedupTokenSet", o.DedupToken != nil),
		slog.Bool("noDedup", o.NoDedup),
	)
}

// Format prints, for every verb, the masked view that
// [Options.LogValue] gives slog.
func (o Options) Format(f fmt.State, verb rune) { redact.Format(f, verb, o.LogValue()) }

// LogValue implements [slog.LogValuer]: the view of the handler's [Options].
func (h *Handler) LogValue() slog.Value {
	if h == nil {
		return slog.GroupValue()
	}

	return h.opts.LogValue()
}

// Format prints, for every verb, the masked view that
// [Handler.LogValue] gives slog.
func (h *Handler) Format(f fmt.State, verb rune) { redact.Format(f, verb, h.LogValue()) }

// LogValue implements [slog.LogValuer]: the number of the keys, which are ids
// of deliveries or operations.
func (d *MemoryDeduper) LogValue() slog.Value {
	if d == nil {
		return slog.GroupValue()
	}

	return slog.GroupValue(slog.Int("keys", d.set.Len()))
}

// Format prints, for every verb, the masked view that
// [MemoryDeduper.LogValue] gives slog.
func (d *MemoryDeduper) Format(f fmt.State, verb rune) { redact.Format(f, verb, d.LogValue()) }
