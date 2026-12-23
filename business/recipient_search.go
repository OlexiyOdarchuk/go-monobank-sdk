package business

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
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

// SalaryRegistryRecipientSearchResponse lists matching rows in registry
// order. RegistryState can be IN_PROGRESS, DONE or REJECTED. It is
// distinct from [RegistryStatus] returned by [Client.SalaryRegistryStatus].
type SalaryRegistryRecipientSearchResponse struct {
	RegistryID        string                   `json:"registryId"`
	RegistryReference *string                  `json:"registryReference"`
	RegistryState     string                   `json:"registryState"`
	Recipients        SalaryRegistryRecipients `json:"recipients"`
}

// SalaryRegistryRecipient is one payment. Even after a registry is DONE,
// an individual payment may change from DONE to REVERSED.
type SalaryRegistryRecipient struct {
	ID             string        `json:"id"`
	FullName       *string       `json:"fullName"`
	INN            *string       `json:"inn"`
	DocumentType   *DocumentType `json:"documentType"`
	DocumentNumber *string       `json:"documentNumber"`
	DocumentSeries *string       `json:"documentSeries"`
	IBAN           *string       `json:"iban"`
	// Amount is in minor units. A missing amount differs from zero.
	Amount *int64 `json:"amount"`
	// Status can be IN_PROGRESS, DONE, REVERSED or FAILED.
	Status    string                        `json:"status"`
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

// SalaryRegistryRecipientErrors lists the problems found in one uploaded
// row. It is a named type for the same reason as [SalaryRegistryRecipients].
type SalaryRegistryRecipientErrors []SalaryRegistryRecipientError

// LogValue implements [slog.LogValuer] for the slice.
func (es SalaryRegistryRecipientErrors) LogValue() slog.Value {
	return listValue(len(es), func(i int) slog.Value { return es[i].LogValue() })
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
	return slog.GroupValue(slog.String("registryState", r.RegistryState), slog.Int("count", len(r.Recipients)))
}

// Format uses the masked view given to slog.
func (r SalaryRegistryRecipientSearchResponse) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, r.LogValue())
}

// LogValue omits personal data and validation messages.
func (r SalaryRegistryRecipient) LogValue() slog.Value {
	return slog.GroupValue(slog.String("status", r.Status), slog.Int("errors", len(r.Errors)))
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
// errors. The bank validates the identifier combination.
//
// There is no pagination: one request returns all matches, bounded only
// by the client's response limit ([monobank.WithMaxResponseSize], which
// fails the call with [monobank.ErrResponseTooLarge]).
//
// The call only reads, but it is a POST without an Idempotency-Key, so
// the default retry policy does not repeat it after a 5xx or 429; set
// [monobank.WithUnsafeRetries] on the client if you want that, since
// repeating this search is harmless. The spec documents 429, so
// expect [monobank.ErrTooManyRequests] under load.
//
// The bank answers 409 (REGISTRY_NOT_PROCESSED) before the registry is
// processed. A registry that is missing, belongs to another company or
// is deleted is a 404 REGISTRY_NOT_FOUND, and a registry without the
// recipient is a 404 RECIPIENT_NOT_FOUND, not an empty list. Both are
// returned as [*monobank.APIError] and match [monobank.ErrNotFound]; tell
// them apart by its ErrorCode. A row whose tax ID or document failed
// validation on upload is stored without it, so searching for that
// identifier gives RECIPIENT_NOT_FOUND as well.
// https://corp-api.monobank.ua/docs/#operation/search-salary-registry-recipients
func (c *Client) SearchSalaryRegistryRecipients(ctx context.Context, in *SearchSalaryRegistryRecipientRequest) (*SalaryRegistryRecipientSearchResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/ext/v2/payments/salary/registries/recipients/search", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out SalaryRegistryRecipientSearchResponse
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}
