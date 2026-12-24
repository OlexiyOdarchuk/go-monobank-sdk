package openbanking

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// ErrInvalidRequest is wrapped in the error of a call whose header or
// body field does not have the form the spec gives it. Nothing is sent.
// The text names the field and the rule, never the value. It is returned
// by [Client.CreateConsent], [Client.CreatePayment] and
// [Client.StartPaymentAuthorisation], which list what they check, and by
// the account-information calls for [AccountOptions.PSUIPAddress].
var ErrInvalidRequest = errors.New("openbanking: invalid request")

// The patterns of the spec, anchored: a field has to match as a whole.
var (
	amountPattern   = regexp.MustCompile(`^-?[0-9]{1,14}(\.[0-9]{1,3})?$`)
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

	// badEscape is a percent sign that two hex digits do not follow.
	badEscape = regexp.MustCompile(`%([^0-9A-Fa-f]|$|[0-9A-Fa-f]([^0-9A-Fa-f]|$))`)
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
	// The pattern allows a sign and zero because the schema is shared with
	// balances and statement entries; a payment is of more than zero.
	if strings.HasPrefix(in.InstructedAmount.Value, "-") || !strings.ContainsAny(in.InstructedAmount.Value, "123456789") {
		return fmt.Errorf("%w: instructedAmount.amount must be more than zero", ErrInvalidRequest)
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
	if uri == "" || (!hasNonURIChar(uri) && isAbsoluteURI(uri)) {
		return nil
	}

	return fmt.Errorf("%w: %s must be an absolute URI (for http and https with a host, a port up to 65535), "+
		"in ASCII, without spaces, control characters, backslashes and bad percent escapes; "+
		"percent-encode other characters of the path and write the host in punycode",
		ErrInvalidRequest, HeaderTPPRedirectURI)
}

// hasNonURIChar looks for what RFC 3986 allows nowhere in a URI and the
// parser lets through or changes: ASCII whitespace, control characters,
// a backslash and anything outside ASCII. It has to run on the text
// itself: url.Parse accepts all of them in some part of an address (any
// control character in the fragment), while the header carries the text
// as given.
func hasNonURIChar(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r >= 0x7f || r == '\\' })
}

// isAbsoluteURI reports whether uri has a scheme and, for http and https,
// a host after "//", which those schemes require. An app's own scheme has
// no such rule: "myapp:done" is a redirect address by RFC 8252, section
// 7.1. A port, which url.Parse accepts at any length, has to fit in 16
// bits, and escapes are checked here because url.Parse does not look at
// those of the query and of an address without a slash.
func isAbsoluteURI(uri string) bool {
	if badEscape.MatchString(uri) {
		return false
	}
	u, err := url.Parse(uri)
	if err != nil || !u.IsAbs() {
		return false
	}
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return false
		}
	}

	return u.Hostname() != "" || (u.Scheme != "http" && u.Scheme != "https")
}

// psuIPv4 returns the value of PSU-IP-Address for ip: the spec types it
// as format: ipv4. An IPv4-mapped IPv6 address (::ffff:203.0.113.7) names
// an IPv4 one, which is returned. An empty ip stays empty and is not
// sent.
func psuIPv4(ip string) (string, error) {
	if ip == "" {
		return "", nil
	}
	// The zone is checked first, because Unmap drops it.
	addr, err := netip.ParseAddr(ip)
	if err == nil && addr.Zone() == "" && addr.Unmap().Is4() {
		return addr.Unmap().String(), nil
	}

	// Not wrapping err: it repeats the address.
	return "", fmt.Errorf("%w: %s must be an IPv4 address", ErrInvalidRequest, HeaderPSUIPAddress)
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
