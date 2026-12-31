package openbanking

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// slog does not consult the LogValue of a nested value: its JSON handler
// writes a struct by its JSON, links included. So every type that holds a
// [Href] masks itself as a whole and shows only which links are present,
// for the reason given on [Href.LogValue].

// LogValue implements [slog.LogValuer]. Only the presence of the link is
// logged.
func (l ConsentLinks) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("startAuthorisationSet", l.StartAuthorisation != nil),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [ConsentLinks.LogValue] gives slog.
func (l ConsentLinks) Format(f fmt.State, verb rune) { redact.Format(f, verb, l.LogValue()) }

// LogValue implements [slog.LogValuer]. Only which links are present is
// logged.
func (l AuthorisationLinks) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("scaRedirectSet", l.SCARedirect != nil),
		slog.Bool("scaStatusLinkSet", l.SCAStatus != nil),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [AuthorisationLinks.LogValue] gives slog.
func (l AuthorisationLinks) Format(f fmt.State, verb rune) { redact.Format(f, verb, l.LogValue()) }

// LogValue implements [slog.LogValuer]. Only the presence of the link is
// logged.
func (l PaymentLinks) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("startAuthorisationSet", l.StartAuthorisation != nil),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [PaymentLinks.LogValue] gives slog.
func (l PaymentLinks) Format(f fmt.State, verb rune) { redact.Format(f, verb, l.LogValue()) }

// LogValue implements [slog.LogValuer]. Only which links are present is
// logged.
func (l AccountReportLinks) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("firstSet", l.First != nil),
		slog.Bool("nextSet", l.Next != nil),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [AccountReportLinks.LogValue] gives slog.
func (l AccountReportLinks) Format(f fmt.State, verb rune) { redact.Format(f, verb, l.LogValue()) }

// LogValue implements [slog.LogValuer]. Of the consent id only the end is
// shown, of the link only its presence; the status stays readable.
func (r CreateConsentResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("consentId", maskConsentID(r.ConsentID)),
		slog.String("consentStatus", string(r.ConsentStatus)),
		slog.Bool("startAuthorisationSet", r.Links.StartAuthorisation != nil),
		slog.Bool("locationSet", r.Location != ""),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [CreateConsentResponse.LogValue] gives slog.
func (r CreateConsentResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The id and the status stay readable;
// of the link only its presence is logged.
func (r CreatePaymentResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("transactionStatus", string(r.TransactionStatus)),
		slog.String("paymentId", r.PaymentID),
		slog.Bool("startAuthorisationSet", r.Links.StartAuthorisation != nil),
		slog.String("scaApproach", string(r.SCAApproach)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [CreatePaymentResponse.LogValue] gives slog.
func (r CreatePaymentResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The merchant's name tells what a
// person bought, so it is reduced to its presence.
func (c CardTransactionDetails) LogValue() slog.Value {
	attrs := make([]slog.Attr, 0, 3)
	if !c.TransactionDateTime.IsZero() {
		attrs = append(attrs, slog.Time("transactionDateTime", c.TransactionDateTime))
	}

	return slog.GroupValue(append(attrs,
		slog.Bool("tradeNameSet", c.TradeName != ""),
		slog.String("merchantCategoryCode", c.MerchantCategoryCode),
	)...)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [CardTransactionDetails.LogValue] gives slog.
func (c CardTransactionDetails) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// LogValue implements [slog.LogValuer]. The certificate names the applicant,
// and the reason is an operator's free text about the application, so
// both are reduced to their presence.
func (r CertificateStatusResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("status", string(r.Status)),
		slog.Bool("certificateSet", r.Certificate != ""),
		slog.Bool("rejectReasonSet", r.RejectReason != ""),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [CertificateStatusResponse.LogValue] gives slog.
func (r CertificateStatusResponse) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, r.LogValue())
}
