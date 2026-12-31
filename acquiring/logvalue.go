package acquiring

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// Card data, card tokens and wallet tokens are what PCI DSS protects,
// so the types that carry them implement [slog.LogValuer] and
// [fmt.Formatter] with the same masked view: a card number keeps its
// last four digits, and card masks, expiry dates, CVVs, cryptograms
// and tokens are hidden.
//
// Several of these types are request bodies. Their JSON is the wire
// format and is not masked; marshal them only to send them.

// LogValue implements [slog.LogValuer].
func (c CardData) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("pan", redact.PAN(c.PAN)),
		slog.String("exp", redact.Secret(c.Exp)),
		slog.String("cvv", redact.Secret(c.CVV)),
	)
}

// Format prints, for every verb, the masked view that
// [CardData.LogValue] gives slog.
func (c CardData) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// LogValue implements [slog.LogValuer]. The 3-D Secure values (Cavv,
// Tavv) authenticate a payment and are hidden like the CVV; the
// identifiers that only name a transaction stay readable.
func (c SyncCardData) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("pan", redact.PAN(c.PAN)),
		slog.String("type", string(c.Type)),
		slog.String("exp", redact.Secret(c.Exp)),
		slog.String("cvv", redact.Secret(c.CVV)),
		slog.String("eciIndicator", c.EciIndicator),
		slog.String("cavv", redact.Secret(c.Cavv)),
		slog.String("tavv", redact.Secret(c.Tavv)),
		slog.String("dsTranId", c.DsTranID),
		slog.String("tReqID", c.TReqID),
		slog.String("mit", c.Mit),
		slog.Float64("sst", c.Sst),
		slog.String("tid", c.Tid),
	)
}

// Format prints, for every verb, the masked view that
// [SyncCardData.LogValue] gives slog.
func (c SyncCardData) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// walletPayloadValue masks a decrypted Apple Pay or Google Pay
// payload: its token is a device card number and is hidden entirely.
func walletPayloadValue(token, exp, eci, cryptogram string) slog.Value {
	return slog.GroupValue(
		slog.String("token", redact.Secret(token)),
		slog.String("exp", redact.Secret(exp)),
		slog.String("eciIndicator", eci),
		slog.String("cryptogram", redact.Secret(cryptogram)),
	)
}

// LogValue implements [slog.LogValuer].
func (p ApplePayPayload) LogValue() slog.Value {
	return walletPayloadValue(p.Token, p.Exp, p.EciIndicator, p.Cryptogram)
}

// Format prints, for every verb, the masked view that
// [ApplePayPayload.LogValue] gives slog.
func (p ApplePayPayload) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue implements [slog.LogValuer].
func (p GooglePayPayload) LogValue() slog.Value {
	return walletPayloadValue(p.Token, p.Exp, p.EciIndicator, p.Cryptogram)
}

// Format prints, for every verb, the masked view that
// [GooglePayPayload.LogValue] gives slog.
func (p GooglePayPayload) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue implements [slog.LogValuer]. A card token charges the card
// without the cardholder, so it is hidden entirely.
func (w WalletData) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("cardToken", redact.Secret(w.CardToken)),
		slog.String("walletId", w.WalletID),
		slog.String("status", string(w.Status)),
	)
}

// Format prints, for every verb, the masked view that
// [WalletData.LogValue] gives slog.
func (w WalletData) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

// LogValue implements [slog.LogValuer]. MaskedPan is hidden as
// well, as in the other types of the package.
func (w WalletCard) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("cardToken", redact.Secret(w.CardToken)),
		slog.String("maskedPan", redact.Secret(w.MaskedPan)),
		slog.String("country", w.Country),
	)
}

// Format prints, for every verb, the masked view that
// [WalletCard.LogValue] gives slog.
func (w WalletCard) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

// LogValue implements [slog.LogValuer].
func (w SubscriptionWalletData) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("cardToken", redact.Secret(w.CardToken)),
		slog.String("walletId", w.WalletID),
		slog.String("status", string(w.Status)),
		slog.String("failureDescription", w.FailureDescription),
	)
}

// Format prints, for every verb, the masked view that
// [SubscriptionWalletData.LogValue] gives slog.
func (w SubscriptionWalletData) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

// LogValue implements [slog.LogValuer]. MerchantPaymInfo can carry
// customer e-mails and free-text comments, so only its presence is
// logged; URLs keep their host.
func (r PaymentDirectRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int64("amount", r.Amount),
		slog.String("ccy", r.Currency.String()),
		slog.Any("cardData", r.CardData),
		slog.Bool("merchantPaymInfoSet", r.MerchantPaymInfo != nil),
		slog.String("webHookUrl", redact.URL(r.WebHookURL)),
		slog.String("paymentType", string(r.PaymentType)),
		slog.Bool("saveCardDataSet", r.SaveCardData != nil),
		slog.String("redirectUrl", redact.URL(r.RedirectURL)),
		slog.String("initiationKind", string(r.InitiationKind)),
	)
}

// Format prints, for every verb, the masked view that
// [PaymentDirectRequest.LogValue] gives slog.
func (r PaymentDirectRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. Of the three card sources only
// those set are logged.
func (r SyncPaymentRequest) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.Int64("amount", r.Amount),
		slog.String("ccy", r.Currency.String()),
		slog.Bool("merchantPaymInfoSet", r.MerchantPaymInfo != nil),
	}
	if r.CardData != nil {
		attrs = append(attrs, slog.Any("cardData", *r.CardData))
	}
	if r.ApplePay != nil {
		attrs = append(attrs, slog.Any("applePay", *r.ApplePay))
	}
	if r.GooglePay != nil {
		attrs = append(attrs, slog.Any("googlePay", *r.GooglePay))
	}

	return slog.GroupValue(attrs...)
}

// Format prints, for every verb, the masked view that
// [SyncPaymentRequest.LogValue] gives slog.
func (r SyncPaymentRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The card token and the Google
// Pay and Apple Pay tokens are hidden.
func (r WalletPaymentRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("cardToken", redact.Secret(r.CardToken)),
		slog.Int64("amount", r.Amount),
		slog.String("ccy", r.Currency.String()),
		slog.String("redirectUrl", redact.URL(r.RedirectURL)),
		slog.String("webHookUrl", redact.URL(r.WebHookURL)),
		slog.String("initiationKind", string(r.InitiationKind)),
		slog.Bool("merchantPaymInfoSet", r.MerchantPaymInfo != nil),
		slog.String("paymentType", string(r.PaymentType)),
		slog.String("gToken", redact.Secret(r.GToken)),
		slog.String("aToken", redact.Secret(r.AToken)),
	)
}

// Format prints, for every verb, the masked view that
// [WalletPaymentRequest.LogValue] gives slog.
func (r WalletPaymentRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. It is needed because slog does
// not consult the LogValue of a nested field: the JSON handler would
// marshal WalletData with its card token. Reference and Destination are
// the merchant's free text, so only their presence is logged.
func (i InvoiceStatusResponse) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.String("invoiceId", i.InvoiceID),
		slog.String("status", string(i.Status)),
		slog.String("failureReason", i.FailureReason),
		slog.String("errCode", i.ErrCode),
		slog.String("amount", i.Amount.String()),
		slog.String("finalAmount", i.FinalAmount.String()),
		slog.String("createdDate", i.CreatedDate),
		slog.String("modifiedDate", i.ModifiedDate),
		slog.Bool("referenceSet", i.Reference != ""),
		slog.Bool("destinationSet", i.Destination != ""),
		slog.Int("cancelList", len(i.CancelList)),
	}
	if i.PaymentInfo != nil {
		attrs = append(attrs, slog.Any("paymentInfo", *i.PaymentInfo))
	}
	if i.WalletData != nil {
		attrs = append(attrs, slog.Any("walletData", *i.WalletData))
	}

	return slog.GroupValue(attrs...)
}

// Format prints, for every verb, the masked view that
// [InvoiceStatusResponse.LogValue] gives slog.
func (i InvoiceStatusResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, i.LogValue()) }

// LogValue implements [slog.LogValuer], for the same reason as
// [InvoiceStatusResponse.LogValue].
func (s SubscriptionStatusResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("subscriptionId", s.SubscriptionID),
		slog.String("status", string(s.Status)),
		slog.String("startDate", s.StartDate),
		slog.String("endDate", s.EndDate),
		slog.Int64("amount", s.Amount),
		slog.String("ccy", s.Currency.String()),
		slog.String("interval", s.Interval),
		slog.String("nextChargeDate", s.NextChargeDate),
		slog.String("cancellationDesc", s.CancellationDesc),
		slog.Int("totalPaid", s.Summary.TotalPaid),
		slog.Int("totalFailed", s.Summary.TotalFailed),
		slog.Any("walletData", s.WalletData),
	)
}

// Format prints, for every verb, the masked view that
// [SubscriptionStatusResponse.LogValue] gives slog.
func (s SubscriptionStatusResponse) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, s.LogValue())
}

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

// LogValue implements [slog.LogValuer]: the settings of the handler, without
// the ids of the deliveries it holds.
func (h *WebhookHandler) LogValue() slog.Value {
	if h == nil {
		return slog.GroupValue()
	}
	o := &h.opts

	return slog.GroupValue(
		slog.Bool("onUnparsedSet", o.OnUnparsed != nil),
		slog.Bool("onErrorSet", o.OnError != nil),
		slog.Duration("bodyTimeout", o.BodyTimeout),
		slog.Duration("eventTimeout", o.EventTimeout),
		slog.Duration("maxAge", o.MaxAge),
		slog.Int64("maxBodyBytes", o.MaxBodyBytes),
		slog.Bool("dedupSet", o.Dedup != nil),
		slog.Bool("dedupContextSet", o.DedupContext != nil),
		slog.Bool("dedupClaimSet", o.DedupClaim != nil),
		slog.Bool("dedupTokenSet", o.DedupToken != nil),
		slog.Bool("noDedup", o.NoDedup),
	)
}

// Format prints, for every verb, the masked view that
// [WebhookHandler.LogValue] gives slog.
func (h *WebhookHandler) Format(f fmt.State, verb rune) { redact.Format(f, verb, h.LogValue()) }
