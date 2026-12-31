package installment

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// The types below carry a customer's name, tax number, phone, identity
// documents, card or account, so they implement [slog.LogValuer] and
// [fmt.Formatter] with the same masked view. slog does not consult the
// LogValue of a nested field, so every type that holds one of them
// masks itself as a whole too.
//
// Their JSON is the wire format and is not masked.

// LogValue implements [slog.LogValuer].
func (r ValidateClientRequest) LogValue() slog.Value {
	return slog.GroupValue(slog.String("phone", redact.Phone(r.Phone)))
}

// Format prints, for every verb, the masked view that
// [ValidateClientRequest.LogValue] gives slog.
func (r ValidateClientRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer].
func (r ValidateClientResponse) LogValue() slog.Value {
	attrs := []slog.Attr{slog.Bool("found", r.Found)}
	if r.Client != nil {
		attrs = append(attrs, slog.Any("client", *r.Client))
	}

	return slog.GroupValue(attrs...)
}

// Format prints, for every verb, the masked view that
// [ValidateClientResponse.LogValue] gives slog.
func (r ValidateClientResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. Products and programs are
// logged as counts.
func (r CreateOrderRequest) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.String("store_order_id", r.StoreOrderID),
		slog.String("client_phone", redact.Phone(r.ClientPhone)),
		slog.String("total_sum", r.TotalSum.String()),
		slog.String("invoice_number", r.Invoice.Number),
		slog.String("invoice_source", string(r.Invoice.Source)),
		slog.Int("available_programs", len(r.AvailablePrograms)),
		slog.Int("products", len(r.Products)),
		slog.String("result_callback", redact.URL(r.ResultCallback)),
		slog.Bool("financial_company_merchant_info_set", r.FinancialCompanyMerchantInfo != nil),
	}
	if r.AdditionalParams != nil {
		attrs = append(attrs, slog.Any("additional_params", *r.AdditionalParams))
	}

	return slog.GroupValue(attrs...)
}

// Format prints, for every verb, the masked view that
// [CreateOrderRequest.LogValue] gives slog.
func (r CreateOrderRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer].
func (p CreateAdditionalParams) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("seller_phone", redact.Phone(p.SellerPhone)),
		slog.Bool("nds_set", p.NDS != nil),
		slog.Bool("ext_initial_sum_set", p.ExtInitialSum != nil),
	)
}

// Format prints, for every verb, the masked view that
// [CreateAdditionalParams.LogValue] gives slog.
func (p CreateAdditionalParams) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue implements [slog.LogValuer]. The card keeps its last four
// digits and the IBAN its country code and last four.
func (o OrderShortInfo) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("total_sum", o.TotalSum.String()),
		slog.String("source", string(o.Source)),
		slog.String("invoice_number", o.InvoiceNumber),
		slog.String("invoice_date", o.InvoiceDate),
		slog.String("point_id", o.PointID),
		slog.String("store_order_id", o.StoreOrderID),
		slog.String("create_timestamp", o.CreateTimestamp),
		slog.Int("reverse_list", len(o.ReverseList)),
		slog.String("maskedCard", redact.CardMask(o.MaskedCard)),
		slog.String("iban", redact.IBAN(o.IBAN)),
	)
}

// Format prints, for every verb, the masked view that
// [OrderShortInfo.LogValue] gives slog.
func (o OrderShortInfo) Format(f fmt.State, verb rune) { redact.Format(f, verb, o.LogValue()) }

// LogValue implements [slog.LogValuer]. Sign and Stamp are hidden; an
// empty one is shown as empty.
func (d OrderData) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Group("header",
			slog.String("request_id", d.Header.RequestID),
			slog.String("answer_datetime", d.Header.AnswerDatetime),
			slog.String("contract_number", d.Header.ContractNumber),
		),
		slog.Any("expansion", d.Expansion),
	)
}

// Format prints, for every verb, the masked view that
// [OrderData.LogValue] gives slog.
func (d OrderData) Format(f fmt.State, verb rune) { redact.Format(f, verb, d.LogValue()) }

// LogValue implements [slog.LogValuer].
func (e Expansion) LogValue() slog.Value {
	attrs := make([]slog.Attr, 0, 6)
	if e.Customer != nil {
		attrs = append(attrs, slog.Any("customer", *e.Customer))
	}
	if e.Invoice != nil {
		attrs = append(attrs, slog.Group("invoice",
			slog.String("invoice_number", e.Invoice.InvoiceNumber),
			slog.String("invoice_date", e.Invoice.InvoiceDate),
			slog.String("invoice_amount", e.Invoice.InvoiceAmount.String()),
		))
	}
	if e.PaymentDestination != nil {
		attrs = append(attrs, slog.Any("payment_destination", *e.PaymentDestination))
	}
	if e.Bank != nil {
		attrs = append(attrs, slog.Group("bank",
			slog.String("bank_name", e.Bank.BankName),
			slog.String("credit_amount", e.Bank.CreditAmount.String()),
		))
	}

	return slog.GroupValue(append(attrs,
		slog.String("sign", redact.Secret(e.Sign)),
		slog.String("stamp", redact.Secret(e.Stamp)),
	)...)
}

// Format prints, for every verb, the masked view that
// [Expansion.LogValue] gives slog.
func (e Expansion) Format(f fmt.State, verb rune) { redact.Format(f, verb, e.LogValue()) }

// LogValue implements [slog.LogValuer].
func (c Customer) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.String("first_name", redact.Name(c.FirstName)),
		slog.String("last_name", redact.Name(c.LastName)),
		slog.String("middle_name", redact.Name(c.MiddleName)),
		slog.String("inn", redact.ID(c.INN)),
	}
	if c.Document != nil {
		attrs = append(attrs, slog.Any("document", *c.Document))
	}

	return slog.GroupValue(attrs...)
}

// Format prints, for every verb, the masked view that
// [Customer.LogValue] gives slog.
func (c Customer) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// LogValue implements [slog.LogValuer]. Only which documents are
// present is logged.
func (d ClientDocuments) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("passport", d.Passport != nil),
		slog.Bool("id_card", d.IDCard != nil),
		slog.Bool("residence_permit", d.ResidencePermit != nil),
		slog.Bool("international_passport", d.InternationalPassport != nil),
	)
}

// Format prints, for every verb, the masked view that
// [ClientDocuments.LogValue] gives slog.
func (d ClientDocuments) Format(f fmt.State, verb rune) { redact.Format(f, verb, d.LogValue()) }

// LogValue implements [slog.LogValuer]. Numbers, series, the issuing
// office and the dates together identify the holder, so all of them
// are hidden.
func (d PassportOrResidencePermitDocument) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("number", redact.ID(d.Number)),
		slog.String("series", redact.ID(d.Series)),
		slog.String("issued", redact.Secret(d.Issued)),
		slog.String("date_of_issue", redact.Secret(d.DateOfIssue)),
	)
}

// Format prints, for every verb, the masked view that
// [PassportOrResidencePermitDocument.LogValue] gives slog.
func (d PassportOrResidencePermitDocument) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, d.LogValue())
}

// LogValue implements [slog.LogValuer]. See
// [PassportOrResidencePermitDocument.LogValue].
func (d IDCardDocument) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("number", redact.ID(d.Number)),
		slog.String("registry_number", redact.ID(d.RegistryNumber)),
		slog.String("issued", redact.Secret(d.Issued)),
		slog.String("date_of_issue", redact.Secret(d.DateOfIssue)),
		slog.String("valid_until", redact.Secret(d.ValidUntil)),
	)
}

// Format prints, for every verb, the masked view that
// [IDCardDocument.LogValue] gives slog.
func (d IDCardDocument) Format(f fmt.State, verb rune) { redact.Format(f, verb, d.LogValue()) }

// LogValue implements [slog.LogValuer]. See
// [PassportOrResidencePermitDocument.LogValue].
func (d InternationalPassport) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("number", redact.ID(d.Number)),
		slog.String("series", redact.ID(d.Series)),
		slog.String("date_of_issue", redact.Secret(d.DateOfIssue)),
		slog.String("valid_until", redact.Secret(d.ValidUntil)),
	)
}

// Format prints, for every verb, the masked view that
// [InternationalPassport.LogValue] gives slog.
func (d InternationalPassport) Format(f fmt.State, verb rune) { redact.Format(f, verb, d.LogValue()) }

// LogValue implements [slog.LogValuer]. The recipient can be a sole
// proprietor, whose name and tax number are personal data.
func (p Payment) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("dest_id", redact.ID(p.DestID)),
		slog.String("dest_name", redact.Name(p.DestName)),
		slog.String("dest_mfo", p.DestMFO),
		slog.String("dest_bank_name", p.DestBankName),
		slog.String("dest_acc_number", redact.IBAN(p.DestAccNo)),
	)
}

// Format prints, for every verb, the masked view that
// [Payment.LogValue] gives slog.
func (p Payment) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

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
func (h *CallbackHandler) LogValue() slog.Value {
	if h == nil {
		return slog.GroupValue()
	}
	o := &h.opts

	return slog.GroupValue(
		slog.Bool("clientSet", o.Client != nil),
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
// [CallbackHandler.LogValue] gives slog.
func (h *CallbackHandler) Format(f fmt.State, verb rune) { redact.Format(f, verb, h.LogValue()) }
