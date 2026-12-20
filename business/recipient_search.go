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
	RegistryID        string                    `json:"registryId"`
	RegistryReference *string                   `json:"registryReference"`
	RegistryState     string                    `json:"registryState"`
	Recipients        []SalaryRegistryRecipient `json:"recipients"`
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
	Status    string                         `json:"status"`
	ReceiptID *string                        `json:"receiptId"`
	Errors    []SalaryRegistryRecipientError `json:"errors"`
}

// SalaryRegistryRecipientError describes a row rejected during upload.
type SalaryRegistryRecipientError struct {
	Description string `json:"description"`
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
// errors. The bank returns 409 before processing and 404 for a missing
// registry or recipient. The bank validates the identifier combination.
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
