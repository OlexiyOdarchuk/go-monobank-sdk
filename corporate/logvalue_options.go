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

// LogValue implements [slog.LogValuer]. The ids of the accounts are reduced to
// their number, and a function or a deduper to whether it is set.
func (o BankRequestOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("keysSet", o.Keys != nil),
		slog.Bool("onRequestSet", o.OnRequest != nil),
		slog.Int("accounts", len(o.Accounts)),
		slog.Bool("onOtherAccountSet", o.OnOtherAccount != nil),
		slog.Bool("onErrorSet", o.OnError != nil),
		slog.Duration("bodyTimeout", o.BodyTimeout),
		slog.Duration("eventTimeout", o.EventTimeout),
		slog.Int64("maxBodyBytes", o.MaxBodyBytes),
		slog.Bool("dedupSet", o.Dedup != nil),
		slog.Bool("dedupContextSet", o.DedupContext != nil),
		slog.Bool("dedupClaimSet", o.DedupClaim != nil),
		slog.Bool("dedupTokenSet", o.DedupToken != nil),
		slog.Bool("noDedup", o.NoDedup),
	)
}

// Format prints, for every verb, the masked view that
// [BankRequestOptions.LogValue] gives slog.
func (o BankRequestOptions) Format(f fmt.State, verb rune) { redact.Format(f, verb, o.LogValue()) }

// LogValue implements [slog.LogValuer]: the view of the handler's [BankRequestOptions].
func (h *BankRequestHandler) LogValue() slog.Value {
	if h == nil {
		return slog.GroupValue()
	}

	return h.opts.LogValue()
}

// Format prints, for every verb, the masked view that
// [BankRequestHandler.LogValue] gives slog.
func (h *BankRequestHandler) Format(f fmt.State, verb rune) { redact.Format(f, verb, h.LogValue()) }
