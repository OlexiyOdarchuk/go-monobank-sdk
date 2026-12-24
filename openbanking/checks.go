package openbanking

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// ErrInvalidRequest is wrapped in the error of a call whose header or
// body field does not have the form the spec gives it. Nothing is sent.
// The text names the field and the rule, never the value. It is returned
// by [Client.CreateConsent], [Client.CreatePayment] and
// [Client.StartPaymentAuthorisation]; each one lists what it checks.
var ErrInvalidRequest = errors.New("openbanking: invalid request")

// The patterns of the spec, anchored: a field has to match as a whole.
var (
	amountPattern   = regexp.MustCompile(`^-?[0-9]{1,14}(\.[0-9]{1,3})?$`)
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
)

// check refuses a body whose amount or currencies do not have the form of
// the spec. The other fields are left to the bank.
func (in *CreatePaymentRequest) check() error {
	if err := checkCurrency("instructedAmount.currency", in.InstructedAmount.Currency); err != nil {
		return err
	}
	if !amountPattern.MatchString(in.InstructedAmount.Value) {
		return fmt.Errorf("%w: instructedAmount.amount must be 1 to 14 digits, "+
			"optionally with a dot and 1 to 3 decimals", ErrInvalidRequest)
	}
	if err := checkAccountCurrency("creditorAccount.currency", in.CreditorAccount.Currency); err != nil {
		return err
	}

	return checkAccountCurrency("debtorAccount.currency", in.DebtorAccount.Currency)
}

// check refuses a body with an account currency that does not have the
// form of the spec. The other fields are left to the bank.
func (in *CreateConsentRequest) check() error {
	for _, group := range []struct {
		name string
		list []AccountAccessRights
	}{
		{"cards", in.Access.Cards},
		{"payments", in.Access.Payments},
		{"savings", in.Access.Savings},
		{"loans", in.Access.Loans},
	} {
		for i := range group.list {
			field := fmt.Sprintf("access.%s[%d].account.currency", group.name, i)
			if err := checkAccountCurrency(field, group.list[i].Account.Currency); err != nil {
				return err
			}
		}
	}

	return nil
}

// checkAccountCurrency accepts an empty code too: the spec does not
// require the currency of an account, and an empty one is not sent.
func checkAccountCurrency(field, code string) error {
	if code == "" {
		return nil
	}

	return checkCurrency(field, code)
}

func checkCurrency(field, code string) error {
	if !currencyPattern.MatchString(code) {
		return fmt.Errorf("%w: %s must be three capital letters (ISO 4217 alpha-3)", ErrInvalidRequest, field)
	}

	return nil
}

// checkRedirectURI accepts an empty address, which is not sent, or an
// absolute URI (the spec's format: uri). The error does not wrap the one
// of url.Parse, because that one repeats the address.
func checkRedirectURI(uri string) error {
	if uri == "" || (!hasSpaceOrControl(uri) && isAbsoluteURI(uri)) {
		return nil
	}

	return fmt.Errorf("%w: %s must be an absolute URI without spaces and control characters",
		ErrInvalidRequest, HeaderTPPRedirectURI)
}

// hasSpaceOrControl looks for ASCII whitespace and control characters.
// It has to run on the text itself: url.Parse accepts a space in the
// path, the query and the fragment, and any control character in the
// fragment, while the header carries the text as given.
func hasSpaceOrControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f })
}

// isAbsoluteURI reports whether uri has a scheme and, for http and https,
// a host, which those schemes require. An address of an app's own scheme
// has no such rule: "myapp:/callback" is an absolute URI.
func isAbsoluteURI(uri string) bool {
	u, err := url.Parse(uri)
	if err != nil || !u.IsAbs() {
		return false
	}

	return u.Hostname() != "" || (u.Scheme != "http" && u.Scheme != "https")
}

// checkSCAPreference accepts the values of the spec's enum, and an empty
// one, which is not sent.
func checkSCAPreference(preference SCAApproach) error {
	switch preference {
	case "", SCARedirect, SCADecoupled:
		return nil
	default:
		return fmt.Errorf("%w: %s must be %s or %s", ErrInvalidRequest,
			HeaderTPPSCAApproachPreference, SCARedirect, SCADecoupled)
	}
}
