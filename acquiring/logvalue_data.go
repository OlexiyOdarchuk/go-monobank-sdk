package acquiring

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// The types below carry order texts, names, tax numbers, IBANs, card
// masks or links. Their masked view hides those and keeps payment ids,
// amounts, statuses and currencies. A type that holds a list of masked
// values shows its length, because slog does not consult the LogValue of
// a nested value: its JSON handler would write the elements by their
// JSON, which is the wire format and is not masked.

// LogValue implements [slog.LogValuer]. The texts of an order, the
// reference included, are free-form and can name the buyer, so they
// are reduced to their presence, and the e-mails, the basket and the
// metadata to their number.
func (m MerchantPaymInfo) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("referenceSet", m.Reference != ""),
		slog.Bool("destinationSet", m.Destination != ""),
		slog.Bool("commentSet", m.Comment != ""),
		slog.Int("customerEmails", len(m.CustomerEmails)),
		slog.Any("discounts", m.Discounts),
		slog.Int("basketOrder", len(m.BasketOrder)),
		slog.Int("metadata", len(m.Metadata)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [MerchantPaymInfo.LogValue] gives slog.
func (m MerchantPaymInfo) Format(f fmt.State, verb rune) { redact.Format(f, verb, m.LogValue()) }

// LogValue implements [slog.LogValuer]. Both fields are reduced to
// their presence, for the reason given on
// [MerchantPaymInfo.LogValue].
func (m SyncMerchantPaymInfo) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("referenceSet", m.Reference != ""),
		slog.Bool("destinationSet", m.Destination != ""),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [SyncMerchantPaymInfo.LogValue] gives slog.
func (m SyncMerchantPaymInfo) Format(f fmt.State, verb rune) { redact.Format(f, verb, m.LogValue()) }

// LogValue implements [slog.LogValuer]. The name, header and footer
// of a line are free text that can name the buyer, so with the icon
// they are reduced to their presence.
func (it BasketItem) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("nameSet", it.Name != ""),
		slog.Float64("qty", it.Qty),
		slog.Int64("sum", it.Sum),
		slog.Int64("total", it.Total),
		slog.Bool("iconSet", it.Icon != ""),
		slog.String("unit", it.Unit),
		slog.String("code", it.Code),
		slog.String("barcode", it.Barcode),
		slog.Bool("headerSet", it.Header != ""),
		slog.Bool("footerSet", it.Footer != ""),
		slog.Any("tax", it.Tax),
		slog.String("uktzed", it.UKTZED),
		slog.Any("discounts", it.Discounts),
		slog.String("splitReceiverId", it.SplitReceiverID),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [BasketItem.LogValue] gives slog.
func (it BasketItem) Format(f fmt.State, verb rune) { redact.Format(f, verb, it.LogValue()) }

// LogValue implements [slog.LogValuer]. The texts are masked as in
// [BasketItem.LogValue].
func (it CancelItem) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("nameSet", it.Name != ""),
		slog.Float64("qty", it.Qty),
		slog.Int64("sum", it.Sum),
		slog.String("code", it.Code),
		slog.String("barcode", it.Barcode),
		slog.Bool("headerSet", it.Header != ""),
		slog.Bool("footerSet", it.Footer != ""),
		slog.Any("tax", it.Tax),
		slog.String("uktzed", it.UKTZED),
		slog.String("splitReceiverId", it.SplitReceiverID),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [CancelItem.LogValue] gives slog.
func (it CancelItem) Format(f fmt.State, verb rune) { redact.Format(f, verb, it.LogValue()) }

// LogValue implements [slog.LogValuer]. fmt does not call methods on
// unexported fields, so the basket masks its lines itself: it shows
// their number and total, and of a refused line only the presence of its
// error, which [Basket.Build] returns.
func (b Basket) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("items", len(b.items)),
		slog.Int64("total", b.Total()),
		slog.Bool("errSet", b.err != nil),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [Basket.LogValue] gives slog.
func (b Basket) Format(f fmt.State, verb rune) { redact.Format(f, verb, b.LogValue()) }

// LogValue implements [slog.LogValuer]. MerchantPaymInfo is reduced
// to its presence, as in [PaymentDirectRequest.LogValue]; URLs keep
// their origin.
func (r CreateInvoiceRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int64("amount", r.Amount),
		slog.String("ccy", r.Currency.String()),
		slog.Bool("merchantPaymInfoSet", r.MerchantPaymInfo != nil),
		slog.String("redirectUrl", redact.URL(r.RedirectURL)),
		slog.String("successUrl", redact.URL(r.SuccessURL)),
		slog.String("failUrl", redact.URL(r.FailURL)),
		slog.String("webHookUrl", redact.URL(r.WebHookURL)),
		slog.Int64("validity", r.Validity),
		slog.String("paymentType", string(r.PaymentType)),
		slog.String("qrId", r.QrID),
		slog.String("code", r.Code),
		slog.Bool("saveCardDataSet", r.SaveCardData != nil),
		slog.Float64("agentFeePercent", r.AgentFeePercent),
		slog.String("tipsEmployeeId", r.TipsEmployeeID),
		slog.String("displayType", string(r.DisplayType)),
		slog.Bool("withAppUrl", r.WithAppURL),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [CreateInvoiceRequest.LogValue] gives slog.
func (r CreateInvoiceRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The links carry payment
// ids, so they keep their origin only.
func (r CreateInvoiceResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("invoiceId", r.InvoiceID),
		slog.String("pageUrl", redact.URL(r.PageURL)),
		slog.String("appUrl", redact.URL(r.AppURL)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [CreateInvoiceResponse.LogValue] gives slog.
func (r CreateInvoiceResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The card mask is hidden.
func (p PaymentInfo) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("maskedPan", redact.Secret(p.MaskedPan)),
		slog.String("approvalCode", p.ApprovalCode),
		slog.String("rrn", p.RRN),
		slog.String("tranId", p.TranID),
		slog.String("terminal", p.Terminal),
		slog.String("bank", p.Bank),
		slog.String("paymentSystem", string(p.PaymentSystem)),
		slog.String("paymentMethod", string(p.PaymentMethod)),
		slog.String("fee", p.Fee.String()),
		slog.String("country", p.Country),
		slog.String("agentFee", p.AgentFee.String()),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [PaymentInfo.LogValue] gives slog.
func (p PaymentInfo) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue implements [slog.LogValuer]. ExtRef is the merchant's own
// text, so only its presence is logged.
func (c CancelOp) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("status", string(c.Status)),
		slog.String("amount", c.Amount.String()),
		slog.String("ccy", c.Currency.String()),
		slog.String("createdDate", c.CreatedDate),
		slog.String("modifiedDate", c.ModifiedDate),
		slog.String("approvalCode", c.ApprovalCode),
		slog.String("rrn", c.RRN),
		slog.Bool("extRefSet", c.ExtRef != ""),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [CancelOp.LogValue] gives slog.
func (c CancelOp) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// LogValue implements [slog.LogValuer]. ExtRef is reduced to its
// presence and Items to their number.
func (r CancelRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("invoiceId", r.InvoiceID),
		slog.Bool("extRefSet", r.ExtRef != ""),
		slog.Int64("amount", r.Amount),
		slog.Int("items", len(r.Items)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [CancelRequest.LogValue] gives slog.
func (r CancelRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. ExtRef is reduced to its
// presence and Items to their number.
func (r PartialCancelRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("invoiceId", r.InvoiceID),
		slog.Bool("extRefSet", r.ExtRef != ""),
		slog.Int64("amount", r.Amount),
		slog.Int("items", len(r.Items)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [PartialCancelRequest.LogValue] gives slog.
func (r PartialCancelRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. Items are reduced to their
// number.
func (r FinalizeRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("invoiceId", r.InvoiceID),
		slog.Int64("amount", r.Amount),
		slog.Int("items", len(r.Items)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [FinalizeRequest.LogValue] gives slog.
func (r FinalizeRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. Items are reduced to their
// number.
func (r PartialFinalizeRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("invoiceId", r.InvoiceID),
		slog.Int64("amount", r.Amount),
		slog.Int("items", len(r.Items)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [PartialFinalizeRequest.LogValue] gives slog.
func (r PartialFinalizeRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The 3-D Secure link keeps its
// origin only.
func (r PaymentDirectResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("invoiceId", r.InvoiceID),
		slog.String("tdsUrl", redact.URL(r.TDSUrl)),
		slog.String("status", string(r.Status)),
		slog.String("failureReason", r.FailureReason),
		slog.String("errCode", r.ErrCode),
		slog.String("amount", r.Amount.String()),
		slog.String("ccy", r.Currency.String()),
		slog.String("createdDate", r.CreatedDate),
		slog.String("modifiedDate", r.ModifiedDate),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [PaymentDirectResponse.LogValue] gives slog.
func (r PaymentDirectResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The check lists what was
// bought: its link keeps the origin only, and the file is reduced to
// its presence.
func (c FiscalCheck) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", c.ID),
		slog.String("type", string(c.Type)),
		slog.String("status", string(c.Status)),
		slog.String("statusDescription", c.StatusDescription),
		slog.String("taxUrl", redact.URL(c.TaxURL)),
		slog.Bool("fileSet", c.File != ""),
		slog.String("fiscalizationSource", string(c.FiscalizationSource)),
		slog.String("splitReceiverId", c.SplitReceiverID),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [FiscalCheck.LogValue] gives slog.
func (c FiscalCheck) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// LogValue implements [slog.LogValuer]. It shows the length of the
// list.
func (r FiscalChecksResponse) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("checks", len(r.Checks)))
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [FiscalChecksResponse.LogValue] gives slog.
func (r FiscalChecksResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The receipt is reduced to its
// presence.
func (r ReceiptResponse) LogValue() slog.Value {
	return slog.GroupValue(slog.Bool("fileSet", r.File != ""))
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [ReceiptResponse.LogValue] gives slog.
func (r ReceiptResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. A merchant can be a sole
// trader, whose name and tax number are personal data, so both are
// hidden.
func (m MerchantDetails) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("merchantId", m.MerchantID),
		slog.String("merchantName", redact.Secret(m.MerchantName)),
		slog.String("edrpou", redact.ID(m.EDRPOU)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [MerchantDetails.LogValue] gives slog.
func (m MerchantDetails) Format(f fmt.State, verb rune) { redact.Format(f, verb, m.LogValue()) }

// LogValue implements [slog.LogValuer]. The name is hidden, and
// ExtRef, the merchant's own text, is reduced to its presence.
func (e Employee) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", e.ID),
		slog.String("name", redact.Secret(e.Name)),
		slog.Bool("extRefSet", e.ExtRef != ""),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [Employee.LogValue] gives slog.
func (e Employee) Format(f fmt.State, verb rune) { redact.Format(f, verb, e.LogValue()) }

// LogValue implements [slog.LogValuer]. It shows the length of the
// list.
func (l EmployeeList) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("list", len(l.List)))
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [EmployeeList.LogValue] gives slog.
func (l EmployeeList) Format(f fmt.State, verb rune) { redact.Format(f, verb, l.LogValue()) }

// LogValue implements [slog.LogValuer]. A submerchant can be a
// person, so the tax number, the IBAN and the owner are hidden.
func (s Submerchant) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("code", s.Code),
		slog.String("edrpou", redact.ID(s.EDRPOU)),
		slog.String("iban", redact.Secret(s.IBAN)),
		slog.String("owner", redact.Secret(s.Owner)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [Submerchant.LogValue] gives slog.
func (s Submerchant) Format(f fmt.State, verb rune) { redact.Format(f, verb, s.LogValue()) }

// LogValue implements [slog.LogValuer]. It shows the length of the
// list.
func (l SubmerchantList) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("list", len(l.List)))
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [SubmerchantList.LogValue] gives slog.
func (l SubmerchantList) Format(f fmt.State, verb rune) { redact.Format(f, verb, l.LogValue()) }

// LogValue implements [slog.LogValuer]. The name can be that of a person,
// so it is hidden.
func (t Terminal) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("code", t.Code),
		slog.String("name", redact.Secret(t.Name)),
		slog.String("terminal", t.Terminal),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [Terminal.LogValue] gives slog.
func (t Terminal) Format(f fmt.State, verb rune) { redact.Format(f, verb, t.LogValue()) }

// LogValue implements [slog.LogValuer]. It shows the length of the
// list.
func (l TerminalListResponse) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("list", len(l.List)))
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [TerminalListResponse.LogValue] gives slog.
func (l TerminalListResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, l.LogValue()) }

// LogValue implements [slog.LogValuer]. A receiver can be a person,
// so the tax number and the name are hidden.
func (r SplitReceiver) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", r.SplitReceiverID),
		slog.String("edrpou", redact.ID(r.OKPO)),
		slog.String("name", redact.Secret(r.Name)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [SplitReceiver.LogValue] gives slog.
func (r SplitReceiver) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. It shows the length of the
// list.
func (r SplitReceiverListResponse) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("list", len(r.List)))
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [SplitReceiverListResponse.LogValue] gives slog.
func (r SplitReceiverListResponse) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, r.LogValue())
}

// LogValue implements [slog.LogValuer]. It hides what
// [SplitReceiver.LogValue] does, and the IBAN.
func (r SplitReceiverDetails) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", r.SplitReceiverID),
		slog.String("edrpou", redact.ID(r.OKPO)),
		slog.String("name", redact.Secret(r.Name)),
		slog.String("status", string(r.Status)),
		slog.String("iban", redact.Secret(r.IBAN)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [SplitReceiverDetails.LogValue] gives slog.
func (r SplitReceiverDetails) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The page link keeps its
// origin only.
func (q QR) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("shortQrId", q.ShortQrID),
		slog.String("qrId", q.QrID),
		slog.String("amountType", q.AmountType),
		slog.String("pageUrl", redact.URL(q.PageURL)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [QR.LogValue] gives slog.
func (q QR) Format(f fmt.State, verb rune) { redact.Format(f, verb, q.LogValue()) }

// LogValue implements [slog.LogValuer]. It shows the length of the
// list.
func (l QRList) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("list", len(l.List)))
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [QRList.LogValue] gives slog.
func (l QRList) Format(f fmt.State, verb rune) { redact.Format(f, verb, l.LogValue()) }

// LogValue implements [slog.LogValuer]. The URLs keep their origin
// only.
func (u SubscriptionWebHookURLs) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("chargeUrl", redact.URL(u.ChargeURL)),
		slog.String("statusUrl", redact.URL(u.StatusURL)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [SubscriptionWebHookURLs.LogValue] gives slog.
func (u SubscriptionWebHookURLs) Format(f fmt.State, verb rune) { redact.Format(f, verb, u.LogValue()) }

// LogValue implements [slog.LogValuer]. URLs keep their origin only.
func (r SubscriptionCreateRequest) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.Int64("amount", r.Amount),
		slog.String("ccy", r.Currency.String()),
		slog.String("redirectUrl", redact.URL(r.RedirectURL)),
	}
	if r.WebHookURLs != nil {
		attrs = append(attrs, slog.Any("webHookUrls", *r.WebHookURLs))
	}
	attrs = append(attrs, slog.String("interval", r.Interval), slog.Int64("validity", r.Validity))

	return slog.GroupValue(attrs...)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [SubscriptionCreateRequest.LogValue] gives slog.
func (r SubscriptionCreateRequest) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, r.LogValue())
}

// LogValue implements [slog.LogValuer]. The page link keeps its
// origin only.
func (r SubscriptionCreateResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("subscriptionId", r.SubscriptionID),
		slog.String("pageUrl", redact.URL(r.PageURL)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [SubscriptionCreateResponse.LogValue] gives slog.
func (r SubscriptionCreateResponse) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, r.LogValue())
}

// LogValue implements [slog.LogValuer]. The card mask is hidden,
// Reference and Destination are reduced to their presence, as in
// [InvoiceStatusResponse.LogValue], and the lists and the metadata to
// their number.
func (s StatementInvoice) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("invoiceId", s.InvoiceID),
		slog.String("status", string(s.Status)),
		slog.String("maskedPan", redact.Secret(s.MaskedPan)),
		slog.String("date", s.Date),
		slog.String("paymentScheme", string(s.PaymentScheme)),
		slog.String("amount", s.Amount.String()),
		slog.String("profitAmount", s.ProfitAmount.String()),
		slog.String("agentFee", s.AgentFee.String()),
		slog.String("ccy", s.Currency.String()),
		slog.String("approvalCode", s.ApprovalCode),
		slog.String("rrn", s.RRN),
		slog.Bool("referenceSet", s.Reference != ""),
		slog.String("shortQrId", s.ShortQrID),
		slog.Bool("destinationSet", s.Destination != ""),
		slog.Int("cancelList", len(s.CancelList)),
		slog.Int("splitReceiverList", len(s.SplitReceiverList)),
		slog.Int("metadata", len(s.Metadata)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [StatementInvoice.LogValue] gives slog.
func (s StatementInvoice) Format(f fmt.State, verb rune) { redact.Format(f, verb, s.LogValue()) }

// LogValue implements [slog.LogValuer]. The card mask is hidden.
func (s StatementRefund) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("amount", s.Amount.String()),
		slog.String("ccy", s.Currency.String()),
		slog.String("date", s.Date),
		slog.String("approvalCode", s.ApprovalCode),
		slog.String("rrn", s.RRN),
		slog.String("maskedPan", redact.Secret(s.MaskedPan)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [StatementRefund.LogValue] gives slog.
func (s StatementRefund) Format(f fmt.State, verb rune) { redact.Format(f, verb, s.LogValue()) }

// LogValue implements [slog.LogValuer]. It shows the length of the
// list.
func (r StatementResponse) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("list", len(r.List)))
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [StatementResponse.LogValue] gives slog.
func (r StatementResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. Of the statement rows only
// the invoice ids are logged.
func (r Reconciliation) LogValue() slog.Value {
	remote := make([]string, len(r.OnlyRemote))
	for i := range r.OnlyRemote {
		remote[i] = r.OnlyRemote[i].InvoiceID
	}

	return slog.GroupValue(
		slog.Any("onlyRemote", remote),
		slog.Any("onlyLocal", r.OnlyLocal),
		slog.Any("mismatches", r.Mismatches),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [Reconciliation.LogValue] gives slog.
func (r Reconciliation) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. It shows the length of the
// list.
func (r WalletResponse) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("wallet", len(r.Wallet)))
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [WalletResponse.LogValue] gives slog.
func (r WalletResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. MaskedPan is hidden;
// CardMask, which holds the card brand, stays readable.
func (t T2PPaymentStatusResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("bank", t.Bank),
		slog.String("terminal", t.Terminal),
		slog.String("paymentType", string(t.PaymentType)),
		slog.String("amount", t.Amount.String()),
		slog.String("ccy", t.Currency),
		slog.String("status", string(t.Status)),
		slog.String("internalPaymentId", t.InternalPaymentID),
		slog.String("externalPaymentId", t.ExternalPaymentID),
		slog.String("transactionId", t.TransactionID),
		slog.String("maskedPan", redact.Secret(t.MaskedPan)),
		slog.String("cardMask", t.CardMask),
		slog.String("approvalCode", t.ApprovalCode),
		slog.String("rrn", t.RRN),
		slog.String("dataTime", t.DataTime),
		slog.String("responseCode", t.ResponseCode),
		slog.String("countryCard", t.CountryCard),
		slog.String("errorMessage", t.ErrorMessage),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [T2PPaymentStatusResponse.LogValue] gives slog.
func (t T2PPaymentStatusResponse) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, t.LogValue())
}

// LogValue implements [slog.LogValuer]. KeyName is the merchant's own
// text, so only its presence is logged; KeyValue is a public key.
func (k MonoPayKey) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("keyId", k.KeyID),
		slog.String("keyValue", k.KeyValue),
		slog.Bool("keyNameSet", k.KeyName != ""),
		slog.String("expiresAt", k.ExpiresAt),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [MonoPayKey.LogValue] gives slog.
func (k MonoPayKey) Format(f fmt.State, verb rune) { redact.Format(f, verb, k.LogValue()) }

// LogValue implements [slog.LogValuer]. KeyName is masked as in
// [MonoPayKey.LogValue].
func (r MonoPayKeyImportRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("keyValue", r.KeyValue),
		slog.Bool("keyNameSet", r.KeyName != ""),
		slog.String("expiresAt", r.ExpiresAt),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [MonoPayKeyImportRequest.LogValue] gives slog.
func (r MonoPayKeyImportRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. It shows the length of the
// list.
func (r MonoPayKeyListResponse) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("result", len(r.Result)))
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [MonoPayKeyListResponse.LogValue] gives slog.
func (r MonoPayKeyListResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }
