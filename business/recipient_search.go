package business

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/readpost"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// SearchSalaryRegistryRecipientRequest selects a registry by ID or
// reference (ID wins) and a recipient by INN or by document type and
// number. A series narrows a passport search and is ignored for ID cards.
type SearchSalaryRegistryRecipientRequest struct {
	RegistryID        string       `json:"registryId,omitempty"`
	RegistryReference string       `json:"registryReference,omitempty"`
	INN               string       `json:"inn,omitempty"`
	DocumentType      DocumentType `json:"documentType,omitempty"`
	DocumentNumber    string       `json:"documentNumber,omitempty"`
	DocumentSeries    string       `json:"documentSeries,omitempty"`
}

// RegistryState is the state of a registry as the recipient search
// reports it. It is a different set of values from [RegistryStatus],
// which [Client.SalaryRegistryStatus] returns. Values the bank may add
// later still decode.
type RegistryState string

// Possible RegistryState values, from the registryState enum of the
// recipient search response in the corp-api spec
// (https://corp-api.monobank.ua/client-specification.yaml).
const (
	// RegistryStateInProgress: the bank is processing the registry and
	// payments are still being made.
	RegistryStateInProgress RegistryState = "IN_PROGRESS"
	// RegistryStateDone: processing is finished. Each payment is DONE,
	// REVERSED or FAILED, and a DONE payment can still become REVERSED.
	RegistryStateDone RegistryState = "DONE"
	// RegistryStateRejected: the bank did not move the funds to the
	// transit account, so no payment was made and every recipient is
	// FAILED.
	RegistryStateRejected RegistryState = "REJECTED"
)

// RecipientPaymentStatus is the state of one payment in a registry
// ([SalaryRegistryRecipient.Status]). Values the bank may add later still
// decode.
type RecipientPaymentStatus string

// Possible RecipientPaymentStatus values, from the status enum of
// SalaryRegistryRecipient in the corp-api spec
// (https://corp-api.monobank.ua/client-specification.yaml).
const (
	// RecipientPaymentInProgress: the payment is being processed.
	RecipientPaymentInProgress RecipientPaymentStatus = "IN_PROGRESS"
	// RecipientPaymentDone: the payment succeeded.
	RecipientPaymentDone RecipientPaymentStatus = "DONE"
	// RecipientPaymentReversed: the recipient's bank returned a payment
	// that had succeeded.
	RecipientPaymentReversed RecipientPaymentStatus = "REVERSED"
	// RecipientPaymentFailed: the payment failed, or the row has
	// validation errors (see [SalaryRegistryRecipient.Errors]).
	RecipientPaymentFailed RecipientPaymentStatus = "FAILED"
)

// SalaryRegistryRecipientSearchResponse lists matching rows in registry
// order. RegistryState is distinct from [RegistryStatus] returned by
// [Client.SalaryRegistryStatus].
type SalaryRegistryRecipientSearchResponse struct {
	RegistryID        string                   `json:"registryId"`
	RegistryReference *string                  `json:"registryReference"`
	RegistryState     RegistryState            `json:"registryState"`
	Recipients        SalaryRegistryRecipients `json:"recipients"`
}

// SalaryRegistryRecipient is one payment. Even after a registry is
// [RegistryStateDone], an individual payment may change from
// [RecipientPaymentDone] to [RecipientPaymentReversed].
type SalaryRegistryRecipient struct {
	ID             string        `json:"id"`
	FullName       *string       `json:"fullName"`
	INN            *string       `json:"inn"`
	DocumentType   *DocumentType `json:"documentType"`
	DocumentNumber *string       `json:"documentNumber"`
	DocumentSeries *string       `json:"documentSeries"`
	IBAN           *string       `json:"iban"`
	// Amount is in minor units. A missing amount differs from zero.
	Amount    *int64                        `json:"amount"`
	Status    RecipientPaymentStatus        `json:"status"`
	ReceiptID *string                       `json:"receiptId"`
	Errors    SalaryRegistryRecipientErrors `json:"errors"`
}

// SalaryRegistryRecipientError describes a row rejected during upload.
type SalaryRegistryRecipientError struct {
	Description string `json:"description"`
}

// SalaryRegistryRecipients is the list of matching payments. It is a
// named type so that the slice itself is masked when logged: slog's JSON
// handler does not call LogValue on the elements of a bare slice.
type SalaryRegistryRecipients []SalaryRegistryRecipient

// LogValue implements [slog.LogValuer] for the slice.
func (rs SalaryRegistryRecipients) LogValue() slog.Value {
	return listValue(len(rs), func(i int) slog.Value { return rs[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (rs SalaryRegistryRecipients) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, rs) }

// SalaryRegistryRecipientErrors lists the problems found in one uploaded
// row. It is a named type for the same reason as [SalaryRegistryRecipients].
type SalaryRegistryRecipientErrors []SalaryRegistryRecipientError

// LogValue implements [slog.LogValuer] for the slice.
func (es SalaryRegistryRecipientErrors) LogValue() slog.Value {
	return listValue(len(es), func(i int) slog.Value { return es[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (es SalaryRegistryRecipientErrors) Format(f fmt.State, verb rune) {
	redact.FormatList(f, verb, es)
}

// LogValue hides all search identifiers.
func (SearchSalaryRegistryRecipientRequest) LogValue() slog.Value {
	return slog.StringValue(redact.Mask)
}

// Format uses the masked view given to slog.
func (r SearchSalaryRegistryRecipientRequest) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, r.LogValue())
}

// LogValue omits registry identifiers and all payment details.
func (r SalaryRegistryRecipientSearchResponse) LogValue() slog.Value {
	return slog.GroupValue(slog.String("registryState", string(r.RegistryState)), slog.Int("count", len(r.Recipients)))
}

// Format uses the masked view given to slog.
func (r SalaryRegistryRecipientSearchResponse) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, r.LogValue())
}

// LogValue omits personal data and validation messages.
func (r SalaryRegistryRecipient) LogValue() slog.Value {
	return slog.GroupValue(slog.String("status", string(r.Status)), slog.Int("errors", len(r.Errors)))
}

// Format uses the masked view given to slog.
func (r SalaryRegistryRecipient) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue hides free text that may identify the recipient.
func (SalaryRegistryRecipientError) LogValue() slog.Value { return slog.StringValue(redact.Mask) }

// Format uses the masked view given to slog.
func (r SalaryRegistryRecipientError) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, r.LogValue())
}

// SearchSalaryRegistryRecipients returns every matching payment in a
// registry submitted for processing, including rows with validation
// errors.
//
// A RegistryID that is not empty must be a UUID, as the spec says (it is
// the ID that [Client.SubmitSalaryRegistryBatch] returned). The SDK refuses
// any other with [ErrInvalidRequest] before any request is made, even when
// RegistryReference is set, since the spec has the bank search by the ID when
// both are given; the error names the field, never the ID. An empty
// RegistryID is left out of the request.
//
// A RegistryID or a RegistryReference is required, and the recipient is given
// by the INN or by DocumentType and DocumentNumber, not by both. The spec
// answers 400 to a request without a registry, without a recipient, with an
// INN and any document field, or with half a document; the SDK refuses these,
// a value of whitespace only and an INN that is not 10 digits, with
// [ErrInvalidRequest] too. A control character in DocumentNumber or
// DocumentSeries is sent as it is: the spec says nothing of it.
//
// There is no pagination: one request returns all matches, bounded only
// by the client's response limit ([monobank.WithMaxResponseSize], which
// fails the call with [monobank.ErrResponseTooLarge]).
//
// Per bank support (2026-12-24), this POST only reads and is safe
// to repeat. The default policy retries 429 and a 5xx but 501 and 505.
// Support gives hourly limits of 5000 reads and 100 writes for corp-api.
//
// The bank answers 409 (REGISTRY_NOT_PROCESSED) before the registry is
// processed. A registry that is missing, belongs to another company or
// is deleted is a 404 REGISTRY_NOT_FOUND, and a registry without the
// recipient is a 404 RECIPIENT_NOT_FOUND, not an empty list. Both are
// returned as [*monobank.APIError] and match [monobank.ErrNotFound]; tell
// them apart by its ErrorCode. A row whose tax ID or document failed
// validation on upload is stored without it, so searching for that
// identifier gives RECIPIENT_NOT_FOUND as well.
//
// A 200 without a registryState, or with a blank one, or without recipients, is
// an error wrapping [monobank.ErrEmptyResponse]. An empty list is not. A
// recipient that cannot be read is left out, and a [monobank.RowError] comes
// beside the result with the others.
// https://corp-api.monobank.ua/docs/#operation/search-salary-registry-recipients
func (c *Client) SearchSalaryRegistryRecipients(ctx context.Context, in *SearchSalaryRegistryRecipientRequest) (*SalaryRegistryRecipientSearchResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if in.RegistryID != "" {
		if err := checkUUID("registryId", in.RegistryID); err != nil {
			return nil, err
		}
	} else if blank(in.RegistryReference) {
		return nil, fmt.Errorf("%w: registryId or registryReference is required", ErrInvalidRequest)
	}
	if err := checkOnePerson("", in.INN, in.DocumentType, in.DocumentNumber, in.DocumentSeries); err != nil {
		return nil, err
	}
	if err := checkPersonNamed("", in.INN, in.DocumentType, in.DocumentNumber, in.DocumentSeries, ""); err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(in, "business", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/ext/v2/payments/salary/registries/recipients/search", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	readpost.Mark(req)
	var out recipientsAnswer
	if err := c.do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	if blank(string(out.RegistryState)) {
		return nil, seen.Missing("registryState", noFieldError("registryState"))
	}
	if out.Recipients.Rows == nil {
		return nil, seen.Missing("recipients", noFieldError("recipients"))
	}

	return out.result(), seen.Rows(lostRows("recipients", out.Recipients.Lost))
}
