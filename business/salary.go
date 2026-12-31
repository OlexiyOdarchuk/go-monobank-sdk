package business

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// ErrBatchSize is returned by [Client.SubmitSalaryRegistryBatch] when
// a batch carries no recipients or more than
// [MaxSalaryBatchRecipients].
var ErrBatchSize = errors.New("business: salary batch size out of range")

// ErrEmptyRegistryReference is returned by
// [Client.SubmitSalaryRegistryBatch] and [Client.FinalizeSalaryRegistry]
// when registryReference is empty or only whitespace. No request was
// sent.
var ErrEmptyRegistryReference = errors.New("business: registry reference is required")

// Limits of the amount of a registry recipient: schemas
// SalaryRecipientModel (v1) and SalaryRegistryBatchRecipientModel (v2).
const (
	minSalaryAmount = 1
	maxSalaryAmount = 10_000_000_000
)

// checkSalaryAmounts checks the amount of each recipient against the spec's
// limits. The error names the recipient by its position, counting from 1,
// and never the amount or anything else the row holds: a row carries a
// name, a tax id and an IBAN.
func checkSalaryAmounts(recipients SalaryRecipients) error {
	for i := range recipients {
		if a := recipients[i].Amount; a < minSalaryAmount || a > maxSalaryAmount {
			return fmt.Errorf("%w: recipient %d: amount must be %d to %d minor units",
				ErrInvalidRequest, i+1, minSalaryAmount, int64(maxSalaryAmount))
		}
	}

	return nil
}

// CreateSalaryRegistry creates a new salary registry. idempotencyKey
// is a UUID (the spec asks for one and recommends v4;
// [NewIdempotencyKey] makes one) that lets you safely retry the call on
// network failures: a repeat with the same key will not create a
// duplicate. An error that says that an earlier attempt may have done the
// operation ([monobank.MayHaveBeenDone]) is to be repeated only with that key.
// The SDK refuses a key that is not a UUID with [ErrInvalidRequest] before any
// request is made, in canonical form (36 characters, hex digits in either case,
// dashes after the 8th, 13th, 18th and 23rd). An empty key is
// [ErrIdempotencyKeyRequired]. The error names the field, never the key.
//
// The amount of each recipient must be 1 to 10000000000 minor units, as
// the spec says. A recipient outside it is [ErrInvalidRequest],
// checked before any request is made, after the key. The error names the
// recipient by its position in the list, counting from 1, never the
// amount. The spec sets no upper limit on the number of recipients of this
// version.
//
// After that the fields the spec requires are checked, also with
// [ErrInvalidRequest]: RegistryName and SalaryRegistryType are not blank;
// SenderIBAN has the form of an IBAN; From and To are dates, YYYY-MM-DD, To not
// before From; there is at least one recipient; and each has an IBAN and a
// FullName. An INN is 10 digits, and no text has a control character, see
// [ErrInvalidRequest]. The spec has no
// rule here for a recipient with both an INN and a document, or with neither,
// so both go to the bank; a blank INN, DocumentType or DocumentNumber, or
// a document without its type or number and without an INN, is refused.
//
// One recipient that does not pass stops the whole registry: nothing is
// sent, and the error names the first such row.
//
// A 200 without an id, or with one of whitespace only, is an error
// wrapping [monobank.ErrEmptyResponse], as is one without a body: the
// registry may exist, but nothing here names it. Repeat the call with the
// same key, which cannot create a second registry but may bring the same
// answer.
//
// An answer with an errCode, an errorCode or an errorDescription is an error,
// and so is one with a field of another type than the spec's, except
// CreateTimestamp: a number there is kept as text and anything else is left
// out. If the answer has the id too, also before the place where it broke off,
// the result comes with the error: something may have been created.
//
// An answer without a state is no error, which would hide the id: State is then
// empty, and [Client.SalaryRegistryStatus] tells the state.
// https://corp-api.monobank.ua/docs/#operation/create-salary-registries
func (c *Client) CreateSalaryRegistry(ctx context.Context, idempotencyKey string,
	in *CreateSalaryRegistryRequest) (*SalaryRegistryCreated, error) {

	if in == nil {
		return nil, ErrNilRequest
	}
	if idempotencyKey == "" {
		return nil, ErrIdempotencyKeyRequired
	}
	if err := checkUUID("Idempotency-Key", idempotencyKey); err != nil {
		return nil, err
	}
	if err := checkSalaryAmounts(in.Recipients); err != nil {
		return nil, err
	}
	if err := checkNotBlank("registryName", in.RegistryName); err != nil {
		return nil, err
	}
	if err := checkRegistry(in.RegistryName, in.SenderIBAN, in.SalaryRegistryType, in.From, in.To); err != nil {
		return nil, err
	}
	if len(in.Recipients) == 0 {
		return nil, fmt.Errorf("%w: recipients must not be empty", ErrInvalidRequest)
	}
	if err := checkRecipients(in.Recipients, false); err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(in, "business", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/ext/v1/payments/salary/registries", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Idempotency-Key", idempotencyKey)

	var out registryCreatedAnswer
	if err := c.do(req, &out, http.StatusOK); err != nil {
		// The id may stand beside an error code. Beside a field that did not
		// decode, or before the place where the answer broke off, it is in
		// out already.
		_ = nofield.Beside(err, &out)
		if !blank(out.ID) {
			return out.result(), err
		}

		return nil, err
	}
	if blank(out.ID) {
		return nil, noIDOfWrite(seen)
	}

	return out.result(), nil
}

// SalaryRegistryTypes returns the list of available salary-registry
// types (for example, SALARY_ADVANCE — "salary advance"). One of
// these aliases must be passed in
// CreateSalaryRegistryRequest.SalaryRegistryType. AdditionalPurposeAllowed
// says whether recipients of that type may carry
// [SalaryRecipient.AdditionalPurpose]. A type that cannot be read is left out,
// and a [monobank.RowError] comes beside the others.
// https://corp-api.monobank.ua/docs/#operation/get-salary-registries-types
func (c *Client) SalaryRegistryTypes(ctx context.Context) ([]SalaryRegistryType, error) {
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/ext/v1/payments/salary/registries/types", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out rowerr.List[SalaryRegistryType]
	if err := c.do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}

	return out.Rows, seen.Rows(lostRows("", out.Lost))
}

// SalaryRegistryStatus returns the current state of a salary
// registry by its ID. The documented statuses are SAVED, IN_PROGRESS,
// PREPARED, CHANGE_REQUIRED, FAILED and SUCCEEDED; use
// [RegistryStatus.Terminal] to stop polling, since it also accepts the
// FAIL / PAYMENTS_DONE spelling of earlier spec versions. For a
// declined registry DeclineReason explains why.
//
// id must be a UUID, as the spec says (it is the ID that
// [Client.CreateSalaryRegistry] or [Client.SubmitSalaryRegistryBatch]
// returned). The SDK refuses anything else, an empty id included, with
// [ErrInvalidRequest] before any request is made; the error names the
// field, never the id.
//
// A 200 without a status, or with one of whitespace only, is an error
// wrapping [monobank.ErrEmptyResponse], as is one without a body, and says
// nothing about the registry: one that is not ready has a status too.
// UpdatedAt and DeclineReason may be empty.
// https://corp-api.monobank.ua/docs/#operation/get-salary-registries-status
func (c *Client) SalaryRegistryStatus(ctx context.Context, id string) (*SalaryRegistryStatus, error) {
	if err := checkUUID("id", id); err != nil {
		return nil, err
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/ext/v1/payments/salary/registries/"+url.PathEscape(id)+"/status", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out registryStatusAnswer
	if err := c.do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(out.Status)) == "" {
		return nil, seen.Missing("status", noFieldError("status"))
	}

	return out.result(), nil
}

// SubmitSalaryRegistryBatch uploads up to [MaxSalaryBatchRecipients]
// recipients into a salary registry. The first call with a new
// RegistryReference creates the registry in [RegistryAPILoading];
// later calls with the same reference append batches to it. Call
// [Client.FinalizeSalaryRegistry] once every batch is uploaded.
// idempotencyKey is a UUID (the spec asks for one and recommends v4;
// [NewIdempotencyKey] makes one) that makes a retry of the same batch
// safe. The SDK refuses a key that is not a UUID with [ErrInvalidRequest]
// before any request is made, in canonical form (36 characters, hex
// digits in either case, dashes after the 8th, 13th, 18th and 23rd). An
// empty key is [ErrIdempotencyKeyRequired]. The error names the field,
// never the key.
//
// Use one key per batch. To another batch of the registry sent with the key of
// an earlier one the bank answers with the result of that one, so its
// recipients are not added and no error says so.
//
// After the key, a batch without recipients, or with more than
// [MaxSalaryBatchRecipients], is [ErrBatchSize]. After that, the amount
// of each recipient must be 1 to 10000000000 minor units, as the spec
// says; a recipient outside it is [ErrInvalidRequest]. Next, a
// RegistryReference that is empty or only whitespace is
// [ErrEmptyRegistryReference]: the spec requires one. Any other is sent
// as given, with the whitespace around it. Then the other required fields
// are checked, with [ErrInvalidRequest]: SenderIBAN has the form of an IBAN;
// SalaryRegistryType is not blank; From and To are dates, YYYY-MM-DD, To not before From; and
// each recipient has an IBAN and either an INN or a document (DocumentType
// and DocumentNumber), not both: the spec says that a row with both is stored
// with an error and is not paid. An INN is 10 digits, and no text has a control
// character. One recipient that does not pass stops
// the whole batch: nothing is sent, and the error names the first such row.
// RegistryName and FullName are optional
// here. All of them are checked before any request is made. The amount error
// names the recipient by its position in the batch, counting from 1, never the
// amount.
//
// A 200 without an id, or with one of whitespace only, is an error
// wrapping [monobank.ErrEmptyResponse], as is one without a body: the
// batch may have been accepted. A repeat with the same key is safe but may
// bring the same answer. The id is not needed to go on: the next batches,
// [Client.FinalizeSalaryRegistry] and
// [Client.SearchSalaryRegistryRecipients] work by RegistryReference.
//
// An answer with an errCode, an errorCode or an errorDescription is an error,
// and so is one with a field of another type than the spec's, except
// CreateTimestamp: a number there is kept as text and anything else is left
// out. If the answer has the id too, also before the place where it broke off,
// the result comes with the error: something may have been created.
//
// An answer without a state is no error, which would hide the id: State is then
// empty, and [Client.SalaryRegistryStatus] tells the state.
// https://corp-api.monobank.ua/docs/#operation/submit-salary-registry-batch
func (c *Client) SubmitSalaryRegistryBatch(ctx context.Context, idempotencyKey string,
	in *SubmitSalaryRegistryBatchRequest) (*SalaryRegistryBatchAccepted, error) {

	if in == nil {
		return nil, ErrNilRequest
	}
	if idempotencyKey == "" {
		return nil, ErrIdempotencyKeyRequired
	}
	if err := checkUUID("Idempotency-Key", idempotencyKey); err != nil {
		return nil, err
	}
	if n := len(in.Recipients); n == 0 || n > MaxSalaryBatchRecipients {
		return nil, fmt.Errorf("%w: %d recipients, want 1..%d",
			ErrBatchSize, n, MaxSalaryBatchRecipients)
	}
	if err := checkSalaryAmounts(in.Recipients); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.RegistryReference) == "" {
		return nil, ErrEmptyRegistryReference
	}
	if err := checkNoControl("registryReference", in.RegistryReference); err != nil {
		return nil, err
	}
	if err := checkRegistry(in.RegistryName, in.SenderIBAN, in.SalaryRegistryType, in.From, in.To); err != nil {
		return nil, err
	}
	if err := checkRecipients(in.Recipients, true); err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(in, "business", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/ext/v2/payments/salary/registries", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Idempotency-Key", idempotencyKey)

	var out batchAcceptedAnswer
	if err := c.do(req, &out, http.StatusOK); err != nil {
		// The id may stand beside an error code. Beside a field that did not
		// decode, or before the place where the answer broke off, it is in
		// out already.
		_ = nofield.Beside(err, &out)
		if !blank(out.ID) {
			return out.result(), err
		}

		return nil, err
	}
	if blank(out.ID) {
		return nil, noIDOfWrite(seen)
	}

	return out.result(), nil
}

// FinalizeSalaryRegistry closes a registry uploaded with
// [Client.SubmitSalaryRegistryBatch]. It moves straight to
// [RegistryAdded] when every batch is processed and otherwise stays in
// [RegistryAPILoading] until they are. So when an answer is lost,
// [Client.SalaryRegistryStatus] does not always tell whether the call arrived:
// [RegistryAPILoading] is also the state after a finalize that worked, until
// every batch is processed.
//
// A registryReference that is empty or only whitespace is
// [ErrEmptyRegistryReference], with no request made. Any other is sent
// as given.
//
// The client retries the call only with [monobank.WithUnsafeRetries]. The
// spec does not say what a repeated finalize answers, so with that option
// a 4xx may follow a finalize that worked.
// https://corp-api.monobank.ua/docs/#operation/finalize-salary-registry-batch
func (c *Client) FinalizeSalaryRegistry(ctx context.Context, registryReference string) error {
	if strings.TrimSpace(registryReference) == "" {
		return ErrEmptyRegistryReference
	}
	body, err := reqtext.Marshal(struct {
		RegistryReference string `json:"registryReference"`
	}{registryReference}, "business", ErrInvalidRequest)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/ext/v2/payments/salary/registries/finalize", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.do(req, nil, http.StatusOK, http.StatusNoContent)
}
