package installment

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// LogValue implements [slog.LogValuer]. The name of the goods is free text
// that can name the buyer, so it is reduced to its presence.
func (p Product) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("name_set", p.Name != ""),
		slog.Int("count", p.Count),
		slog.String("sum", p.Sum.String()),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [Product.LogValue] gives slog.
func (p Product) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue implements [slog.LogValuer]. The products are logged as their
// number, because slog does not consult the LogValue of an element, and
// the callback address keeps only its origin.
func (r CreateQRCartRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("qr_id", r.QRID),
		slog.String("store_order_id", r.StoreOrderID),
		slog.Int("products", len(r.Products)),
		slog.String("result_callback", redact.URL(r.ResultCallback)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [CreateQRCartRequest.LogValue] gives slog.
func (r CreateQRCartRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The store can belong to a sole
// proprietor, whose name, tax number and account are personal data.
func (m FinancialCompanyMerchantInfo) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("store_name_set", m.StoreName != ""),
		slog.String("edrpou_code", redact.ID(m.EDRPOUCode)),
		slog.String("iban_account", redact.IBAN(m.IBANAccount)),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [FinancialCompanyMerchantInfo.LogValue] gives slog.
func (m FinancialCompanyMerchantInfo) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, m.LogValue())
}

// LogValue implements [slog.LogValuer]. BankExecutive is a person and keeps
// only the first letter; the rest is the bank's own data and the terms
// of the credit. The raw amounts repeat CreditAmount and
// CustomerPayAmount, so they are left out.
func (b Bank) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("agreement", b.Agreement),
		slog.String("agreement_date", b.AgreementDate),
		slog.String("credit_amount", b.CreditAmount.String()),
		slog.String("customer_pay_amount", b.CustomerPayAmount.String()),
		slog.String("product_types", b.ProductTypes),
		slog.String("bank_id", b.BankID),
		slog.String("bank_name", b.BankName),
		slog.String("bank_executive", redact.Name(b.BankExecutive)),
		slog.Int("available_parts_count", b.AvailablePartsCount),
		slog.String("credit_product", b.CreditProduct),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [Bank.LogValue] gives slog.
func (b Bank) Format(f fmt.State, verb rune) { redact.Format(f, verb, b.LogValue()) }
