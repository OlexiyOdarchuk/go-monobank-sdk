package business

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// ErrInvalidRequest is returned before any request is made when a field is
// outside the limits of the published spec. The error text names the field
// and its limit, never its value; for a row of a list, also its position
// counting from 1. Every call but [Client.SaveWebhook], which has
// [ErrInvalidWebhook], returns it for text that is not UTF-8, for example in
// windows-1251, in the body, the path or the query; there a row is counted from
// 0, as in recipients[0].fullName. The other calls that return it are the payment instruction
// [Client.PreparePayment], the salary calls [Client.CreateSalaryRegistry]
// and [Client.SubmitSalaryRegistryBatch] (an Idempotency-Key that is not
// empty and is not a UUID; the amount of a recipient; a required field that
// is empty or blank; the IBANs; the dates; the tax number and the document),
// [Client.SalaryRegistryStatus] (an id that is not a UUID),
// [Client.SearchSalaryRegistryRecipients] (a RegistryID that is set and is
// not a UUID; no registry; the tax number and the document), the payslip calls
// [Client.UploadPayslips], [Client.DeletePayslips], [Client.ImportStatus],
// [Client.DeleteImport], [Client.SendPayslipsToMobile] and [Client.PayslipPDF]
// (the period; for [Client.UploadPayslips] also the number of employees and
// their rows, and for [Client.DeletePayslips] that the list is not empty), the
// contacts calls [Client.Contacts] (a limit above 500, a negative offset),
// [Client.SearchContacts] (the same, and a query of 1 or 2 characters),
// [Client.SearchContactsAll] (the query; the iterator yields the error),
// [Client.ContactByID], [Client.DeleteContact] and [Client.DeleteContactsBatch]
// (an id that is not a UUID), [Client.CreateContact] (the tax number, the
// document and the IBAN), [Client.Account], [Client.Statement] (also a limit
// above 500), [Client.StatementAll] and [Client.AccountBalances] (the IBAN of
// the account; for the last also the dates). [Client.PreparePayment] also
// returns it for an Idempotency-Key outside 3 to 256 characters, or with
// whitespace at its ends or control characters. Each one lists its limits.
//
// An IBAN is checked by its form: 2 capital letters, 2 digits and 1 to 30
// Latin letters or digits, without spaces, and 29 characters in all for UA. Its
// check digits are left to the bank. A tax number (INN) is 10 digits. A control
// character is refused in the texts of [Client.PreparePayment], of the contact
// and salary calls and of [Client.UploadPayslips]; the purpose of a payment and
// the attributes of a payslip may have line breaks and tabs. AdditionalInfo of a
// payment is an exception: the spec's pattern .{6,130} takes every character but
// a line break, so other control characters are sent as they are. The spec says
// nothing of control characters in a name, a code or a reference: that rule is
// the SDK's. A reference that only looks something up or finalizes a registry
// is not checked for them.
//
// The SDK also returns this error for an empty or blank path id in
// [Client.PaymentState]; for an empty or blank id in
// a query or a body in [Client.PaymentStateByReference],
// [Client.PayslipPDF], [Client.UploadPayslips] and [Client.DeletePayslips];
// and for a blank value in [Client.PreparePayment], which lists the fields.
var ErrInvalidRequest = errors.New("business: invalid request")

// PreparePayment creates a payment draft and sends it into the
// company's signing flow (via the business cabinet / mobile). The
// returned [PaymentPrepared.ID] is the key for polling the state via
// [Client.PaymentState]. idempotencyKey is required: use a new
// UUID v4 per logical attempt — repeating with the same key is safe.
// An error that says that an earlier attempt may have done the operation, a 4xx
// after a 502 for example, is to be repeated only with that key:
// [monobank.MayHaveBeenDone] is true for it.
// An empty key is [ErrIdempotencyKeyRequired].
//
// A 200 without an id, or with one of whitespace only, is an error
// wrapping [monobank.ErrEmptyResponse], as is one without a body: the
// draft may exist, but nothing here names it. A repeat with the same key
// is safe but may bring the same answer; if you set ExternalReference,
// [Client.PaymentStateByReference] finds the payment by it.
//
// The limits of the spec are checked first, and a value outside them is
// [ErrInvalidRequest] with no request made. Lengths are in
// characters, not bytes:
//
//   - idempotencyKey: 3 to 256, when not empty, without whitespace at its
//     ends (a header loses it, so two keys could become the same one) and
//     without control characters; any other key is sent as it is
//   - Destination: 6 to 420, not blank, without control characters but line
//     breaks (\n, \r) and tabs
//   - Amount: 1 to 10000000000 minor units
//   - Currency: 980, the only one the spec allows; "UAH" is refused
//   - PayCode: exactly 3, when set
//   - AdditionalInfo: 6 to 130 without a line break, when set
//   - ExternalReference: 3 to 256 and not blank, when set
//   - UltimateDebit.Name: 3 to 240, when UltimateDebit is set
//
// SenderIBAN and Receiver.IBAN have the form of an IBAN, see
// [ErrInvalidRequest]. Receiver.EDRPOU, Receiver.Name and, when UltimateDebit is
// set, its ID must not be empty or blank either. None of these, nor PayCode,
// ExternalReference and UltimateDebit.Name, may have a control character.
//
// The spec gives Receiver.EDRPOU and Receiver.Name no form, so only the two
// swapped are refused: a name that is nothing but 8 to 10 digits, and a code
// without a digit, unless it is all Latin letters. Such a code goes to the bank,
// which decides: for now it cannot prepare a payment to a recipient by an
// identity document (monobank staff, API developers' chat, December 2026).
//
// An answer with an errCode, an errorCode or an errorDescription is an error.
// If it has the id too, also before the place where the answer broke off, the
// result comes with the error: something may have been created.
//
// https://corp-api.monobank.ua/docs/#operation/prepare-payment
func (c *Client) PreparePayment(ctx context.Context, idempotencyKey string,
	in *PaymentRequest) (*PaymentPrepared, error) {

	if in == nil {
		return nil, ErrNilRequest
	}
	if idempotencyKey == "" {
		return nil, ErrIdempotencyKeyRequired
	}
	if err := checkLength("Idempotency-Key", idempotencyKey, minPaymentKeyLength, maxPaymentKeyLength); err != nil {
		return nil, err
	}
	if err := checkHeaderValue("Idempotency-Key", idempotencyKey); err != nil {
		return nil, err
	}
	if err := checkPaymentRequest(in); err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(in, "business", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/ext/v1/payment/prepare", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Idempotency-Key", idempotencyKey)

	var out paymentPreparedAnswer
	if err := c.do(req, &out, http.StatusOK); err != nil {
		// As in CreateSalaryRegistry.
		_ = nofield.Beside(err, &out)
		if !blank(out.ID) {
			return &out.PaymentPrepared, err
		}

		return nil, err
	}
	if blank(out.ID) {
		return nil, noIDOfWrite(seen)
	}

	return &out.PaymentPrepared, nil
}

// Limits of the CreatePaymentRequest schema, and of the idempotency-key header
// of the prepare operation (minLength 3, maxLength 256).
const (
	minPaymentAmount    = 1
	maxPaymentAmount    = 10_000_000_000
	minPaymentKeyLength = 3
	maxPaymentKeyLength = 256
)

// paymentCurrency is "the only possible currency" of CreatePaymentRequest:
// the numeric ISO 4217 code of the hryvnia.
const paymentCurrency = "980"

// lineTerminators are the characters that "." does not match in an
// ECMA 262 pattern, the dialect OpenAPI uses.
const lineTerminators = "\n\r\u2028\u2029"

// checkPaymentRequest checks in against the limits of the spec's
// CreatePaymentRequest and UltimateDebitDto schemas. An empty field that
// omitempty keeps out of the JSON is not checked: whether a payment
// needs it depends on its kind, which the bank decides.
func checkPaymentRequest(in *PaymentRequest) error {
	if err := checkLength("destination", in.Destination, 6, 420); err != nil {
		return err
	}
	if err := checkNotBlank("destination", in.Destination); err != nil {
		return err
	}
	if err := checkText("destination", in.Destination); err != nil {
		return err
	}
	if in.Amount < minPaymentAmount || in.Amount > maxPaymentAmount {
		return fmt.Errorf("%w: amount must be %d to %d minor units",
			ErrInvalidRequest, minPaymentAmount, int64(maxPaymentAmount))
	}
	if in.Currency != paymentCurrency {
		return fmt.Errorf("%w: currency must be %s", ErrInvalidRequest, paymentCurrency)
	}
	if err := checkPaymentNames(in); err != nil {
		return err
	}
	if in.PayCode != "" {
		if err := checkLength("payCode", in.PayCode, 3, 3); err != nil {
			return err
		}
		if err := checkNoControl("payCode", in.PayCode); err != nil {
			return err
		}
	}
	if in.AdditionalInfo != "" {
		if err := checkLength("additionalInfo", in.AdditionalInfo, 6, 130); err != nil {
			return err
		}
		if strings.ContainsAny(in.AdditionalInfo, lineTerminators) {
			return fmt.Errorf("%w: additionalInfo must not have a line break", ErrInvalidRequest)
		}
	}
	if in.ExternalReference != "" {
		if err := checkLength("externalReference", in.ExternalReference, 3, 256); err != nil {
			return err
		}
		if err := checkNotBlank("externalReference", in.ExternalReference); err != nil {
			return err
		}
		if err := checkNoControl("externalReference", in.ExternalReference); err != nil {
			return err
		}
	}
	if in.UltimateDebit != nil {
		if err := checkNotBlank("ultimateDebit.id", in.UltimateDebit.ID); err != nil {
			return err
		}
		if err := checkNoControl("ultimateDebit.id", in.UltimateDebit.ID); err != nil {
			return err
		}
		if err := checkLength("ultimateDebit.name", in.UltimateDebit.Name, 3, 240); err != nil {
			return err
		}

		return checkNoControl("ultimateDebit.name", in.UltimateDebit.Name)
	}

	return nil
}

// checkPaymentNames checks the required fields that say who pays whom.
func checkPaymentNames(in *PaymentRequest) error {
	if err := checkIBAN("senderIban", in.SenderIBAN); err != nil {
		return err
	}
	if err := checkIBAN("receiver.iban", in.Receiver.IBAN); err != nil {
		return err
	}
	for _, f := range []struct{ name, value string }{
		{"receiver.edrpou", in.Receiver.EDRPOU},
		{"receiver.name", in.Receiver.Name},
	} {
		if err := checkNotBlank(f.name, f.value); err != nil {
			return err
		}
		if err := checkNoControl(f.name, f.value); err != nil {
			return err
		}
	}

	return checkReceiver(in.Receiver.EDRPOU, in.Receiver.Name)
}

func checkNotBlank(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%w: %s is empty or blank", ErrInvalidRequest, field)
	}

	return nil
}

// checkLength counts characters, as minLength and maxLength do: a
// Cyrillic letter is one, though it is two bytes.
func checkLength(field, value string, minLen, maxLen int) error {
	n := utf8.RuneCountInString(value)
	if n >= minLen && n <= maxLen {
		return nil
	}
	if minLen == maxLen {
		return fmt.Errorf("%w: %s must be exactly %d characters", ErrInvalidRequest, field, minLen)
	}

	return fmt.Errorf("%w: %s must be %d to %d characters", ErrInvalidRequest, field, minLen, maxLen)
}

// PaymentState returns the lifecycle state of a payment by its
// internal Mono id (DRAFT, DECLINED, or IN_STATEMENT — the final
// state implies the result should be looked up in the statement via
// [Client.Operation]).
//
// A 200 without a state, or with one of whitespace only, is an error
// wrapping [monobank.ErrEmptyResponse], as is one without a body, and says
// nothing about the payment. The spec lists no state for "not known yet".
// An answer without the id is accepted. An empty or blank id returns
// [ErrInvalidRequest] before sending.
// https://corp-api.monobank.ua/docs/#operation/get-payment-state
func (c *Client) PaymentState(ctx context.Context, id string) (*PaymentState, error) {
	if err := checkPathID("id", id); err != nil {
		return nil, err
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/ext/v1/payment/"+url.PathEscape(id)+"/state", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out PaymentState
	if err := c.do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(out.State)) == "" {
		return nil, seen.Missing("state", noFieldError("state"))
	}

	return &out, nil
}

// PaymentStateByReference looks up a payment by the
// externalReference you added in [Client.PreparePayment]. Handy when
// the network failed after PreparePayment and you do not know the id
// but do know your reference.
//
// A missing or blank state is an error, as in [Client.PaymentState]. An
// answer without the id is accepted, and PaymentState.ID is then empty.
// An empty or blank externalReference returns [ErrInvalidRequest] before
// the request.
// https://corp-api.monobank.ua/docs/#operation/get-payment-state-by-external-reference
func (c *Client) PaymentStateByReference(ctx context.Context, externalReference string) (*PaymentState, error) {
	if strings.TrimSpace(externalReference) == "" {
		return nil, fmt.Errorf("%w: externalReference is empty or blank", ErrInvalidRequest)
	}
	q := url.Values{}
	q.Set("externalReference", externalReference)
	uri := "/ext/v1/payment/state?" + q.Encode()

	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out PaymentState
	if err := c.do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(out.State)) == "" {
		return nil, seen.Missing("state", noFieldError("state"))
	}

	return &out, nil
}
