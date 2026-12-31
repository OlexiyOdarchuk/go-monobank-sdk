package openbanking

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ErrInvalidRequest is wrapped in the error of a call whose header, path
// or query parameter, or body field does not have the form or a value the
// spec gives it, or breaks a rule that the method's doc calls the SDK's
// own. So it is for text that is not UTF-8, for example in windows-1251, in the
// path, the query or the body. Nothing is sent. The text names the field and the rule,
// never the value. Each method lists what it checks. Beyond that, every
// method checks its [PaymentProduct], if it takes one, and its
// X-Request-ID, see [ContextWithRequestID] and [RequestIDAuth].
//
// A refused value of an enum is one the spec does not list. Values in the
// bank's answers are not checked: one the SDK does not know still decodes.
var ErrInvalidRequest = errors.New("openbanking: invalid request")

// The patterns of the spec, anchored: a field has to match as a whole.
var (
	amountPattern   = regexp.MustCompile(`^-?[0-9]{1,14}(\.[0-9]{1,3})?$`)
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
	ibanPattern     = regexp.MustCompile(`^[A-Z]{2}[0-9]{2}[a-zA-Z0-9]{1,30}$`)

	// uuidPattern is the spec's format: uuid, of any version and case.
	uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

	// The forms the spec's description of creditorId gives by type.
	usrcPattern     = regexp.MustCompile(`^[0-9]{8}$`)
	rnrctPattern    = regexp.MustCompile(`^[0-9]{10}$`)
	passportPattern = regexp.MustCompile(`^([АБВГҐДЕЄЖЗИІЇЙКЛМНОПРСТУФХЦЧШЩЬЮЯ]{2}[0-9]{6}|[0-9]{9})$`)
	foreignPattern  = regexp.MustCompile(`^[A-Z]{2}[0-9]{6}$`)

	// badEscape is a percent sign that two hex digits do not follow.
	badEscape = regexp.MustCompile(`%([^0-9A-Fa-f]|$|[0-9A-Fa-f]([^0-9A-Fa-f]|$))`)
)

// refuse names the field and what the spec asks of it.
func refuse(field, rule string) error {
	return fmt.Errorf("%w: %s %s", ErrInvalidRequest, field, rule)
}

// check refuses a body with a field that does not have the form of the
// spec, in the order of the fields.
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
	// The spec requires no field of an account, but a creditorAccount without
	// an IBAN names nobody to pay.
	if in.CreditorAccount.IBAN == "" {
		return refuse("creditorAccount.iban", "must be set")
	}
	if err := checkAccount("creditorAccount", in.CreditorAccount.IBAN, in.CreditorAccount.Currency); err != nil {
		return err
	}
	if err := in.Creditor.check(); err != nil {
		return err
	}
	if err := checkAccount("debtorAccount", in.DebtorAccount.IBAN, in.DebtorAccount.Currency); err != nil {
		return err
	}

	return checkRemittance(in.RemittanceInformationUnstructured)
}

// check refuses a beneficiary without a name or with an identifier that is
// not of its type. The spec gives no form for the last three types.
func (c Creditor) check() error {
	if err := checkText("creditor.name", c.Name, 140); err != nil {
		return err
	}
	var ok bool
	var form string
	switch c.CreditorIDType {
	case CreditorUSRC:
		ok, form = usrcPattern.MatchString(c.CreditorID) && !onlyZeros(c.CreditorID), "8 digits, not all zeros"
	case CreditorRNRCT:
		ok, form = rnrctPattern.MatchString(c.CreditorID) && !onlyZeros(c.CreditorID), "10 digits, not all zeros"
	case CreditorPassport:
		ok, form = passportPattern.MatchString(c.CreditorID),
			"2 capital Ukrainian letters (Cyrillic, not Latin) and 6 digits, or 9 digits"
	case CreditorOther:
		ok, form = foreignPattern.MatchString(c.CreditorID), "2 capital Latin letters and 6 digits"
	case CreditorUnknown, CreditorTransit, CreditorNotApplicable:
		if isBlank(c.CreditorID) {
			return refuse("creditor.creditorId", "must not be blank for "+string(c.CreditorIDType))
		}
		ok = true
	default:
		return refuse("creditor.creditorIdType", "must be RNRCT, PSPT, OT, UNKN, USRC, TRAN or NA")
	}
	if !ok {
		return refuse("creditor.creditorId", "must be "+form+" for "+string(c.CreditorIDType))
	}

	return nil
}

func onlyZeros(s string) bool { return strings.Trim(s, "0") == "" }

// checkRemittance accepts no purpose, which is not sent, or exactly one. A
// blank one is refused: leaving the field unset says the same.
func checkRemittance(lines []string) error {
	const field = "remittanceInformationUnstructured"
	if len(lines) > 1 {
		return refuse(field, "must have exactly one element")
	}
	if len(lines) == 1 {
		return checkText(field, lines[0], 420)
	}

	return nil
}

// check refuses a body with a field that does not have the form of the
// spec, in the order of the fields. The spec gives frequencyPerDay no
// minimum, but 0 is what a forgotten field holds.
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
			field := fmt.Sprintf("access.%s[%d]", group.name, i)
			account := group.list[i].Account
			if err := checkAccount(field+".account", account.IBAN, account.Currency); err != nil {
				return err
			}
			if err := checkRights(field+".rights", group.list[i].Rights); err != nil {
				return err
			}
		}
	}
	if in.ConsentType != ConsentDetailed {
		return refuse("consentType", "must be "+string(ConsentDetailed))
	}
	if in.ValidTo.IsZero() {
		return refuse("validTo", "must be set")
	}
	if in.FrequencyPerDay < 1 {
		return refuse("frequencyPerDay", "must be at least 1")
	}

	return nil
}

// checkRights refuses a list without elements and a value that the spec
// does not list. The spec requires the list and gives it no minimum of
// elements. A nil one would go out as null, an empty one as [], and both
// ask for no access, so they get the same error.
func checkRights(field string, rights []AccessRight) error {
	if len(rights) == 0 {
		return refuse(field, "must have at least one element")
	}
	for i, right := range rights {
		switch right {
		case AccessAccountDetails, AccessBalances, AccessTransactions:
		default:
			return refuse(fmt.Sprintf("%s[%d]", field, i), "must be accountDetails, balances or transactions")
		}
	}

	return nil
}

// check refuses an application with a field that is blank or longer than
// the spec allows. csrPem has no limit there.
func (in *CertificateRequest) check() error {
	for _, f := range []struct {
		name, value string
		most        int
	}{
		{"organization", in.Organization, 500},
		{"contactPerson", in.ContactPerson, 200},
		{"phone", in.Phone, 50},
		{"email", in.Email, 200},
		{"description", in.Description, 2000},
		{"edrpou", in.EDRPOU, 10},
	} {
		if err := checkText(f.name, f.value, f.most); err != nil {
			return err
		}
	}
	if isBlank(in.CSRPEM) {
		return refuse("csrPem", "must not be blank")
	}

	return nil
}

// isBlank reports whether s is empty or whitespace only. The spec does not
// speak of whitespace; the SDK takes such a text for an empty one.
func isBlank(s string) bool { return strings.TrimSpace(s) == "" }

// checkText refuses a text that is blank or longer than most. The spec's
// maxLength counts characters, not bytes.
func checkText(field, value string, most int) error {
	if isBlank(value) {
		return refuse(field, "must not be blank")
	}
	if utf8.RuneCountInString(value) > most {
		return refuse(field, "must be at most "+strconv.Itoa(most)+" characters")
	}

	return nil
}

// checkAccount checks the two fields of an account of a request body.
func checkAccount(field, iban, currency string) error {
	if err := checkIBAN(field+".iban", iban); err != nil {
		return err
	}

	return checkAccountCurrency(field+".currency", currency)
}

// checkIBAN accepts an empty IBAN too: the spec requires it nowhere, and
// an empty one is not sent. The payee's is required before this check.
func checkIBAN(field, iban string) error {
	if iban == "" || ibanPattern.MatchString(iban) {
		return nil
	}

	return refuse(field, "must be an IBAN: 2 capital letters, 2 digits and 1 to 30 Latin letters or digits, without spaces")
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
// absolute URI (the spec's format: uri, which is RFC 3986).
func checkRedirectURI(uri string) error {
	if uri == "" {
		return nil
	}
	if rule := brokenURIRule(uri); rule != "" {
		return refuse(HeaderTPPRedirectURI, rule)
	}

	return nil
}

// brokenURIRule returns the first rule uri breaks, or "". The rules and
// their order are those of the Rust SDK. They look at the text itself,
// because the header carries it as given, while url.Parse accepts or
// changes much of what RFC 3986 forbids (a space, most control characters
// of a fragment, a backslash, a second @). The result holds nothing of the
// address or of the parser's error, which repeats it.
func brokenURIRule(uri string) string {
	switch {
	case strings.ContainsFunc(uri, func(r rune) bool { return r >= utf8.RuneSelf }):
		return "must be ASCII: percent-encode other characters of the path and the query, and write the host in punycode"
	case strings.ContainsFunc(uri, func(r rune) bool { return r <= ' ' || r == 0x7f }):
		return "must not have spaces or control characters"
	case strings.ContainsAny(uri, "\"<>^`{|}"):
		return "must not have a character RFC 3986 does not allow: \" < > ^ ` { | }"
	}
	authority, host := uriAuthority(uri)
	switch {
	case !bracketsAroundHost(uri, host):
		return "must not have [ or ] except around an IPv6 address as the host"
	case strings.Contains(uri, `\`):
		return "must not have a backslash"
	}
	// The next rule is about the escapes, and url.Parse refuses some of
	// them, so it gets the address without the percent signs. An underscore
	// is allowed everywhere they are, and in no place they are not.
	u, err := url.Parse(strings.ReplaceAll(uri, "%", "_"))
	switch {
	case err != nil || !u.IsAbs() || !validPort(u.Port()):
		return "must be an absolute URI, with a valid host if it has one and a port up to 65535"
	case badEscape.MatchString(uri):
		return "must have two hex digits after every %"
	case u.Scheme != "http" && u.Scheme != "https":
		// An app's own scheme needs no host: "myapp:done" is a redirect
		// address by RFC 8252, section 7.1.
		return ""
	case strings.Count(authority, "@") > 1:
		return "must not have more than one @ before the path (http and https)"
	case u.Hostname() == "":
		return "must have // and a host after the scheme (http and https)"
	case strings.Contains(host, "%"):
		return "must not have a percent escape in the host (http and https)"
	}

	return ""
}

// uriAuthority returns what stands between "//" and the path, the query or
// the fragment, and its part after the user info: the host with its port.
// Both are empty for a URI without "//".
func uriAuthority(uri string) (authority, host string) {
	_, rest, _ := strings.Cut(uri, ":")
	authority, ok := strings.CutPrefix(rest, "//")
	if !ok {
		return "", ""
	}
	if end := strings.IndexAny(authority, "/?#"); end >= 0 {
		authority = authority[:end]
	}

	return authority, authority[strings.LastIndex(authority, "@")+1:]
}

// bracketsAroundHost reports whether uri has no brackets, or one pair that
// host starts with.
func bracketsAroundHost(uri, host string) bool {
	brackets := strings.Count(uri, "[") + strings.Count(uri, "]")

	return brackets == 0 ||
		brackets == 2 && strings.HasPrefix(host, "[") && strings.Contains(host, "]")
}

// validPort accepts no port, or one that fits in 16 bits; url.Parse
// accepts any number of digits.
func validPort(port string) bool {
	if port == "" {
		return true
	}
	_, err := strconv.ParseUint(port, 10, 16)

	return err == nil
}

// check returns the options as they are sent, with the address of the PSU
// as [psuIPv4] gives it and the types of its ids.
func (o InitiationOptions) check() (InitiationOptions, error) {
	if err := checkRedirectURI(o.TPPRedirectURI); err != nil {
		return o, err
	}
	psuIP, err := psuIPv4(o.PSU.IPAddress)
	if err != nil {
		return o, err
	}
	o.PSU.IPAddress = psuIP
	if err := o.PSU.checkIDs(); err != nil {
		return o, err
	}
	// The type has one value in the spec, so an id without it is still clear.
	if o.PSU.ID != "" {
		o.PSU.IDType = PSUIDTypeIBAN
	}
	if o.PSU.CorporateID != "" {
		o.PSU.CorporateIDType = PSUIDTypeIBAN
	}

	return o, nil
}

// checkIDs refuses an identifier that is not an IBAN, the only type the
// spec has for both, a type other than that, and a type without an
// identifier. All four may be empty, which leaves the header out.
func (p PSU) checkIDs() error {
	if err := checkIBAN(HeaderPSUID, p.ID); err != nil {
		return err
	}
	if err := checkPSUIDType(HeaderPSUIDType, HeaderPSUID, p.IDType, p.ID); err != nil {
		return err
	}
	if err := checkIBAN(HeaderPSUCorporateID, p.CorporateID); err != nil {
		return err
	}

	return checkPSUIDType(HeaderPSUCorporateIDType, HeaderPSUCorporateID, p.CorporateIDType, p.CorporateID)
}

func checkPSUIDType(header, idHeader string, kind PSUIDType, id string) error {
	switch {
	case kind == "":
		return nil
	case kind != PSUIDTypeIBAN:
		return refuse(header, "must be "+string(PSUIDTypeIBAN))
	case id == "":
		return refuse(header, "must not be set without "+idHeader)
	default:
		return nil
	}
}

// checkPaymentProduct accepts the values of the spec's enum.
func checkPaymentProduct(product PaymentProduct) error {
	switch product {
	case CreditTransfers, InstantCreditTransfers:
		return nil
	default:
		return refuse("paymentProduct", "must be "+string(CreditTransfers)+" or "+string(InstantCreditTransfers))
	}
}

// checkBookingStatus accepts the values of the spec's enum.
func checkBookingStatus(status BookingStatus) error {
	switch status {
	case BookingBooked, BookingPending, BookingBoth:
		return nil
	default:
		return refuse("bookingStatus", "must be booked, pending or both")
	}
}

// checkRequestID accepts a UUID in the hyphenated form.
func checkRequestID(id string) error {
	if uuidPattern.MatchString(id) {
		return nil
	}

	return refuse(HeaderRequestID, "must be a UUID: 8-4-4-4-12 hexadecimal digits with hyphens")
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
