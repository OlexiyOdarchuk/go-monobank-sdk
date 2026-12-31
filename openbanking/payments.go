package openbanking

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
)

// paymentsPath is the payment-initiation collection; the payment
// product is the next segment.
const paymentsPath = pathPrefix + "/v2/payments"

// CreatePaymentRequest is the single-payment body (the Berlin Group
// singlePaymentCore). Creditor, CreditorAccount, InstructedAmount and
// DebtorAccount are mandatory.
type CreatePaymentRequest struct {
	// InstructedAmount is the amount to transfer; its currency must
	// match both accounts, otherwise the bank answers
	// [CodeCurrencyMismatch].
	InstructedAmount Amount `json:"instructedAmount"`
	// CreditorAccount is the beneficiary's account. Its IBAN is
	// mandatory.
	CreditorAccount PaymentAccountReference `json:"creditorAccount"`
	// Creditor names and identifies the beneficiary.
	Creditor Creditor `json:"creditor"`
	// DebtorAccount is the payer's account — the one the payment is
	// authorised from. The spec states no ownership rule beyond that.
	DebtorAccount PaymentAccountReference `json:"debtorAccount"`
	// RemittanceInformationUnstructured is the payment purpose. The
	// spec allows exactly one element of at most 420 characters (the
	// 140-character limit applies only to the same field on statement
	// entries, [Transaction]). Leave the field unset to send no purpose.
	RemittanceInformationUnstructured []string `json:"remittanceInformationUnstructured,omitempty"`
}

// PaymentLinks is the _links object of a created payment.
type PaymentLinks struct {
	// StartAuthorisation is the URL behind
	// [Client.StartPaymentAuthorisation]; informational, the SDK
	// builds the path itself.
	StartAuthorisation *Href `json:"startAuthorisation,omitempty"`
}

// CreatePaymentResponse is the body of a successful
// [Client.CreatePayment]. The bank assigns PaymentID. Calls using it in
// a path send the ID as given after the [ErrEmptyID] checks and leave the
// max70Text limit of 70 characters to the bank.
type CreatePaymentResponse struct {
	TransactionStatus TransactionStatus `json:"transactionStatus"`
	PaymentID         string            `json:"paymentId"`
	Links             PaymentLinks      `json:"_links,omitzero"`
	// SCAApproach is the approach the bank chose, from the
	// ASPSP-SCA-Approach header; empty when there is none. It is not part of
	// the body, so it is not in the JSON either.
	SCAApproach SCAApproach `json:"-"`
}

// PaymentStatusResponse is the status-only projection of a payment.
type PaymentStatusResponse struct {
	TransactionStatus TransactionStatus `json:"transactionStatus"`
}

// Payment is the stored state of an initiated payment.
type Payment struct {
	TransactionStatus TransactionStatus       `json:"transactionStatus"`
	PaymentID         string                  `json:"paymentId"`
	InstructedAmount  Amount                  `json:"instructedAmount,omitzero"`
	CreditorAccount   PaymentAccountReference `json:"creditorAccount,omitzero"`
	Creditor          Creditor                `json:"creditor,omitzero"`
	DebtorAccount     PaymentAccountReference `json:"debtorAccount,omitzero"`
}

// PaymentAuthorisationsResponse lists the authorisation processes
// started for a payment.
type PaymentAuthorisationsResponse struct {
	AuthorisationIDs []string `json:"authorisationIds"`
}

// AuthorisationStatusResponse is the SCA status of one authorisation.
type AuthorisationStatusResponse struct {
	SCAStatus SCAStatus `json:"scaStatus"`
}

// paymentPath builds /v2/payments/{product}/{paymentId} and validates
// both segments: every method that takes a product refuses one the spec
// does not list with [ErrInvalidRequest]. suffix is appended verbatim
// ("", "/status", "/authorisations", …).
func paymentPath(product PaymentProduct, paymentID, suffix string) (string, error) {
	if badPathSegment(string(product)) || badID(paymentID) {
		return "", ErrEmptyID
	}
	if err := checkPaymentProduct(product); err != nil {
		return "", err
	}

	return paymentsPath + "/" + url.PathEscape(string(product)) +
		"/" + url.PathEscape(paymentID) + suffix, nil
}

// CreatePayment initiates a single credit transfer. The payment is
// only registered here — no money moves until the PSU authorises it
// through [Client.StartPaymentAuthorisation].
//
// The request is sent once, also with [monobank.WithUnsafeRetries]:
// a repeat could register a second payment. After a timeout or a 5xx the
// payment may be registered.
//
// After a 201 whose answer cannot be used or has an errCode, an errorCode or an
// errorDescription the error is an [AcceptedError],
// and the result has what could be read. Do not repeat the call then.
//
// product selects the rail: [CreditTransfers] or
// [InstantCreditTransfers]. opts.PSU.IPAddress is mandatory.
//
// Refused with [ErrInvalidRequest], nothing sent: the product first, then
// the fields of the body in their order, the redirect address and the PSU:
//   - a product other than those two;
//   - an amount that does not match the spec's pattern
//     -?[0-9]{1,14}(\.[0-9]{1,3})? as written (a fourth decimal is refused
//     even when it is 0), or that is zero or less, although the pattern
//     allows it;
//   - a currency of the amount or of an account that is not three capital
//     letters (an account's may be empty);
//   - an IBAN of an account that does not match
//     [A-Z]{2}[0-9]{2}[a-zA-Z0-9]{1,30}, so one with spaces too; the one of
//     DebtorAccount may be empty;
//   - a [Creditor] whose Name is blank or over 140 characters, whose
//     CreditorIDType is not one of the constants, or whose CreditorID is
//     blank or does not have the form of its type;
//   - a RemittanceInformationUnstructured of more than one element, or with
//     one that is blank or over 420 characters;
//   - an [InitiationOptions.TPPRedirectURI] that is not an absolute URI, and
//     a [PSU] with an address that is not IPv4 or an identifier that is not
//     an IBAN.
//
// Lengths are counted in characters, not bytes. Blank is empty or
// whitespace only. The spec does not refuse a blank text, nor a
// CreditorAccount without an IBAN, which names nobody to pay: these are the
// SDK's own rules. A DebtorAccount without an IBAN, which the spec allows
// too, is left to the bank.
func (c *Client) CreatePayment(
	ctx context.Context, product PaymentProduct, in *CreatePaymentRequest, opts InitiationOptions,
) (*CreatePaymentResponse, error) {
	if badPathSegment(string(product)) {
		return nil, ErrEmptyID
	}
	if in == nil {
		return nil, ErrNilRequest
	}
	if opts.PSU.IPAddress == "" {
		return nil, ErrMissingPSUIPAddress
	}
	if err := checkPaymentProduct(product); err != nil {
		return nil, err
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	opts, err := opts.check()
	if err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(in, "openbanking", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	uri := paymentsPath + "/" + url.PathEscape(string(product))
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost, uri, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	opts.PSU.apply(req.Header)
	setIfNotEmpty(req.Header, HeaderTPPRedirectURI, opts.TPPRedirectURI)

	out, err := create[createPaymentWire](c, req, "CreatePayment", "paymentId", "transactionStatus")

	return out.response(), err
}

// Payment reads back a payment: its status, amount and both parties.
// See [CreatePaymentResponse] for the length of paymentID.
func (c *Client) Payment(ctx context.Context, product PaymentProduct, paymentID string) (*Payment, error) {
	uri, err := paymentPath(product, paymentID, "")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return read[Payment](c, req, "transactionStatus", "paymentId")
}

// PaymentStatus reads only the transaction status. Use it for
// polling after an authorisation, until [TransactionStatus.IsFinal]:
// [TransactionStatus.IsDebited] then tells a payment that was made from
// one that was rejected or cancelled. A poll of
// [Client.PaymentAuthorisationStatus] ends on [SCAStatus.IsFinal].
func (c *Client) PaymentStatus(
	ctx context.Context, product PaymentProduct, paymentID string,
) (*PaymentStatusResponse, error) {
	uri, err := paymentPath(product, paymentID, "/status")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return read[PaymentStatusResponse](c, req, "transactionStatus")
}

// CancelPayment cancels a payment; [StatusCancelled] is the state
// the spec defines for that outcome. The bank answers 204 with no
// body. The spec states no precondition, so which payments are still
// cancellable is up to the bank — check the status afterwards.
//
// By default the request is repeated after a 5xx but 501 and 505, and after
// an attempt that got no answer ([monobank.WithRetry]). The first attempt may cancel the
// payment all the same, and the repeated one then gets a 4xx for a payment
// that is no longer cancellable. So when a repeated attempt ends in a 4xx,
// CancelPayment reads [Client.PaymentStatus]: [StatusCancelled] is success,
// any other status returns the bank's 4xx, and a failed read returns an
// error wrapping [ErrOutcomeUnknown], the 4xx [monobank.APIError] and the
// read's error. An id set with [ContextWithRequestID] goes with the DELETE;
// the read has its own. A 404 of that read, after a 404 with an empty body
// or a JSON object too, is success. A 4xx is returned as it is on the first
// attempt and after attempts refused with 429. After any other error, a
// timeout or a 5xx included, the payment may or may not have been
// cancelled: read its status before acting.
func (c *Client) CancelPayment(ctx context.Context, product PaymentProduct, paymentID string) error {
	uri, err := paymentPath(product, paymentID, "")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, uri, http.NoBody)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	return c.remove(req, func(ctx context.Context) (bool, error) {
		st, err := c.PaymentStatus(ctx, product, paymentID)
		if err != nil {
			return false, err
		}

		return st.TransactionStatus == StatusCancelled, nil
	})
}

// StartPaymentAuthorisation opens the SCA process for a payment.
//
// The request is sent once, also with [monobank.WithUnsafeRetries]:
// a repeat could start a second process. After a timeout or a 5xx
// [Client.PaymentAuthorisations] lists the processes that were started.
//
// After a 201 whose answer cannot be used or has an errCode, an errorCode or an
// errorDescription the error is an [AcceptedError],
// and the result has what could be read. Do not repeat the call then. A
// scaRedirect link without an address is such an answer.
//
// Under [SCARedirect] the response carries Links.SCARedirect — send
// the PSU there. Under [SCADecoupled] it does not: the PSU confirms
// in their own banking app, and the TPP polls
// [Client.PaymentAuthorisationStatus] (or [Client.PaymentStatus])
// instead. opts.SCAApproachPreference is only a hint; the bank picks
// the approach from the customer type. A preference other than
// [SCARedirect], [SCADecoupled] or empty is [ErrInvalidRequest], nothing
// sent.
func (c *Client) StartPaymentAuthorisation(
	ctx context.Context, product PaymentProduct, paymentID string, opts AuthorisationOptions,
) (*StartAuthorisationResponse, error) {
	uri, err := paymentPath(product, paymentID, "/authorisations")
	if err != nil {
		return nil, err
	}
	if err := checkSCAPreference(opts.SCAApproachPreference); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	setIfNotEmpty(req.Header, HeaderTPPSCAApproachPreference, string(opts.SCAApproachPreference))

	out, err := create[startAuthorisationWire](c, req, "StartPaymentAuthorisation", "authorisationId", "scaStatus")

	return out.response(), err
}

// PaymentAuthorisations lists the ids of the authorisation processes
// started for a payment. The spec does not say when a payment gets
// more than one, so do not assume the list has a single element.
func (c *Client) PaymentAuthorisations(
	ctx context.Context, product PaymentProduct, paymentID string,
) ([]string, error) {
	uri, err := paymentPath(product, paymentID, "/authorisations")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	out, err := read[PaymentAuthorisationsResponse](c, req, "authorisationIds")
	if err != nil {
		return nil, err
	}

	if slices.ContainsFunc(out.AuthorisationIDs, isBlank) {
		return nil, noField("authorisationIds")
	}

	return out.AuthorisationIDs, nil
}

// PaymentAuthorisationStatus reads the SCA status of one
// authorisation. It is the polling endpoint of the [SCADecoupled]
// flow, where there is no redirect to bring the PSU back. Poll until
// [SCAStatus.IsFinal], which says how the authentication ended, not
// whether the payment was made. For that poll [Client.PaymentStatus]
// until [TransactionStatus.IsFinal].
func (c *Client) PaymentAuthorisationStatus(
	ctx context.Context, product PaymentProduct, paymentID, authorisationID string,
) (*AuthorisationStatusResponse, error) {
	if badID(authorisationID) {
		return nil, ErrEmptyID
	}
	uri, err := paymentPath(product, paymentID, "/authorisations/"+url.PathEscape(authorisationID))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return read[AuthorisationStatusResponse](c, req, "scaStatus")
}
