package openbanking

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The forms and enums below are copied from the spec, version 2026.11.10.
// Its patterns are not anchored; the SDK reads them as the whole value.

// The spec's IBAN: [A-Z]{2,2}[0-9]{2,2}[a-zA-Z0-9]{1,30}.
var (
	goodIBANs = []string{
		"UA413220010000026206347644036", "UA173220010000026002700000121", // the spec's examples
		"UA973220010000026204373247216", // the spec's test account
		"GB82WEST12345698765432", "UA411", "UA41a", "ZZ00Z", "UA41" + strings.Repeat("a", 30),
	}
	badIBANs = []string{
		"UA41", "UA4", "UA", "U", "41", " ", "UA41" + strings.Repeat("1", 31),
		"ua413220010000026206347644036", "Ua413220010000026206347644036", "U1413220010000026206347644036",
		"UA4A3220010000026206347644036", "UAA13220010000026206347644036", "413220010000026206347644036",
		"UA41 3220 0100 0002 6206 3476 4403 6", "UA41-3220", "UA41_3220", " UA413220010000026206347644036",
		"UA413220010000026206347644036 ", "UA413220010000026206347644036\n", "\nUA413220010000026206347644036",
		"UA41322001000002620634764403Ї", "ЇA413220010000026206347644036", "UА413220010000026206347644036",
		"UA٤١3220010000026206347644036", "@A413220010000026206347644036", "[A413220010000026206347644036", "UA413220\x00",
	}
)

// refusesWithoutValue is requireRefused plus the rule that an error never
// holds the value.
func refusesWithoutValue(t *testing.T, err error, got *capture, field, value string) {
	t.Helper()
	requireRefused(t, err, got, field)
	if len(value) > 3 {
		assert.NotContains(t, err.Error(), value)
	}
}

func TestCreatePayment_ibans(t *testing.T) {
	fields := map[string]func(*CreatePaymentRequest) *string{
		"creditorAccount.iban": func(in *CreatePaymentRequest) *string { return &in.CreditorAccount.IBAN },
		"debtorAccount.iban":   func(in *CreatePaymentRequest) *string { return &in.DebtorAccount.IBAN },
	}
	for field, of := range fields {
		for _, iban := range goodIBANs {
			t.Run(field+"/sent/"+iban, func(t *testing.T) {
				in := validPayment()
				*of(in) = iban
				got, err := createPayment(t, in, testConsentOptions())
				require.NoError(t, err)
				assert.Contains(t, string(got.Body), `"iban":"`+iban+`"`)
			})
		}
		for _, iban := range badIBANs {
			t.Run(field+"/refused/"+strconv.Quote(iban), func(t *testing.T) {
				in := validPayment()
				*of(in) = iban
				got, err := createPayment(t, in, testConsentOptions())
				refusesWithoutValue(t, err, got, field, iban)
			})
		}
	}
	// The spec requires the IBAN of neither account. Only the payer's may be
	// left out.
	t.Run("debtorAccount.iban/left out", func(t *testing.T) {
		in := validPayment()
		in.DebtorAccount.IBAN = ""
		got, err := createPayment(t, in, testConsentOptions())
		require.NoError(t, err)
		assert.Equal(t, 1, strings.Count(string(got.Body), `"iban"`))
	})
	for name, account := range map[string]PaymentAccountReference{"empty": {}, "currency only": {Currency: "UAH"}} {
		t.Run("creditorAccount.iban/refused/"+name, func(t *testing.T) {
			in := validPayment()
			in.CreditorAccount = account
			got, err := createPayment(t, in, testConsentOptions())
			requireRefusedAs(t, err, got, "creditorAccount.iban must be set")
		})
	}
}

// accessGroups is every list of accounts of a consent.
var accessGroups = map[string]func(*AccountAccess) []AccountAccessRights{
	"cards":    func(a *AccountAccess) []AccountAccessRights { return a.Cards },
	"payments": func(a *AccountAccess) []AccountAccessRights { return a.Payments },
	"savings":  func(a *AccountAccess) []AccountAccessRights { return a.Savings },
	"loans":    func(a *AccountAccess) []AccountAccessRights { return a.Loans },
}

func TestCreateConsent_ibans(t *testing.T) {
	for group, of := range accessGroups {
		for i := range 2 {
			field := "access." + group + "[" + strconv.Itoa(i) + "].account.iban"
			for _, iban := range badIBANs {
				t.Run(field+"/refused/"+strconv.Quote(iban), func(t *testing.T) {
					in := validConsent()
					of(&in.Access)[i].Account.IBAN = iban
					got, err := createConsent(t, in, testConsentOptions())
					refusesWithoutValue(t, err, got, field, iban)
				})
			}
			for _, iban := range append([]string{""}, goodIBANs...) {
				t.Run(field+"/sent/"+iban, func(t *testing.T) {
					in := validConsent()
					of(&in.Access)[i].Account.IBAN = iban
					_, err := createConsent(t, in, testConsentOptions())
					require.NoError(t, err)
				})
			}
		}
	}
}

// The spec's accessRightsCodes: accountDetails, balances, transactions. The
// field is required; that it has an element is the SDK's own rule.
func TestCreateConsent_rights(t *testing.T) {
	for group, of := range accessGroups {
		for i := range 2 {
			field := "access." + group + "[" + strconv.Itoa(i) + "].rights"
			for name, tc := range map[string]struct {
				rights []AccessRight
				field  string
			}{
				"empty value":    {[]AccessRight{""}, field + "[0]"},
				"not listed":     {[]AccessRight{"owner"}, field + "[0]"},
				"another case":   {[]AccessRight{"Balances"}, field + "[0]"},
				"trailing space": {[]AccessRight{"balances "}, field + "[0]"},
				"second":         {[]AccessRight{"balances", "payments"}, field + "[1]"},
				"joined":         {[]AccessRight{"balances,transactions"}, field + "[0]"},
			} {
				t.Run(field+"/refused/"+name, func(t *testing.T) {
					in := validConsent()
					of(&in.Access)[i].Rights = tc.rights
					got, err := createConsent(t, in, testConsentOptions())
					requireRefused(t, err, got, tc.field)
				})
			}
			for name, rights := range map[string][]AccessRight{"nil": nil, "empty list": {}} {
				t.Run(field+"/refused/"+name, func(t *testing.T) {
					in := validConsent()
					of(&in.Access)[i].Rights = rights
					got, err := createConsent(t, in, testConsentOptions())
					requireRefusedAs(t, err, got, field+" must have at least one element")
				})
			}
			for name, rights := range map[string][]AccessRight{
				"accountDetails": {"accountDetails"}, "balances": {"balances"}, "transactions": {"transactions"},
				"all": {"accountDetails", "balances", "transactions"},
			} {
				t.Run(field+"/sent/"+name, func(t *testing.T) {
					in := validConsent()
					of(&in.Access)[i].Rights = rights
					got, err := createConsent(t, in, testConsentOptions())
					require.NoError(t, err)
					assert.NotContains(t, string(got.Body), "null")
				})
			}
		}
	}
}

// The spec's enum of consentType on creation is detailed.
func TestCreateConsent_consentType(t *testing.T) {
	for _, kind := range []ConsentType{"", "accountList", "Detailed", "detailed ", "bankOffered"} {
		t.Run(strconv.Quote(string(kind)), func(t *testing.T) {
			in := validConsent()
			in.ConsentType = kind
			got, err := createConsent(t, in, testConsentOptions())
			requireRefused(t, err, got, "consentType")
		})
	}
}

func TestCreateConsent_validTo(t *testing.T) {
	for name, date := range map[string]Date{"zero": {}, "zero time": NewDate(time.Time{})} {
		t.Run(name, func(t *testing.T) {
			in := validConsent()
			in.ValidTo = date
			got, err := createConsent(t, in, testConsentOptions())
			requireRefused(t, err, got, "validTo")
		})
	}
	t.Run("sent", func(t *testing.T) {
		got, err := createConsent(t, validConsent(), testConsentOptions())
		require.NoError(t, err)
		assert.Contains(t, string(got.Body), `"validTo":"2024-12-31"`)
	})
}

// What the spec leaves open goes to the bank: no account at all.
func TestCreateConsent_leftToTheBank(t *testing.T) {
	in := validConsent()
	in.Access = AccountAccess{}
	_, err := createConsent(t, in, testConsentOptions())
	require.NoError(t, err)
}

// The spec gives the required integer no minimum; at least 1 is the SDK's
// own rule.
func TestCreateConsent_frequencyPerDay(t *testing.T) {
	for _, n := range []int{1, 2, 4, 1000, math.MaxInt32} {
		t.Run("sent/"+strconv.Itoa(n), func(t *testing.T) {
			in := validConsent()
			in.FrequencyPerDay = n
			got, err := createConsent(t, in, testConsentOptions())
			require.NoError(t, err)
			assert.Contains(t, string(got.Body), `"frequencyPerDay":`+strconv.Itoa(n)+`}`)
		})
	}
	for _, n := range []int{0, -1, -4, math.MinInt32} {
		t.Run("refused/"+strconv.Itoa(n), func(t *testing.T) {
			in := validConsent()
			in.FrequencyPerDay = n
			got, err := createConsent(t, in, testConsentOptions())
			requireRefusedAs(t, err, got, "frequencyPerDay must be at least 1")
		})
	}
}

// whiteSpace is every character with the White_Space property of Unicode,
// from PropList.txt.
const whiteSpace = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006" +
	"\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

// blanks are texts that say no more than an empty one.
func blanks() []string {
	list := []string{"", "   ", whiteSpace, strings.Repeat(" ", 3000)}
	for _, r := range whiteSpace {
		list = append(list, string(r))
	}

	return list
}

// Text of whitespace only is refused like an empty one: the SDK's own rule.
func TestCreatePayment_blankText(t *testing.T) {
	fields := map[string]func(*CreatePaymentRequest, string){
		"creditor.name must not be blank": func(in *CreatePaymentRequest, s string) { in.Creditor.Name = s },
		"remittanceInformationUnstructured must not be blank": func(in *CreatePaymentRequest, s string) {
			in.RemittanceInformationUnstructured = []string{s}
		},
	}
	for _, kind := range []CreditorIDType{"UNKN", "TRAN", "NA"} {
		fields["creditor.creditorId must not be blank for "+string(kind)] = func(in *CreatePaymentRequest, s string) {
			in.Creditor.CreditorIDType, in.Creditor.CreditorID = kind, s
		}
	}
	for text, set := range fields {
		for _, blank := range blanks() {
			in := validPayment()
			set(in, blank)
			got, err := createPayment(t, in, testConsentOptions())
			requireRefusedAs(t, err, got, text)
		}
		// A character that is not whitespace makes a text, which is sent as
		// given, with the whitespace around it.
		for _, value := range []string{" x ", "\u00a0Ї", "0\t", "-", "\u200b"} {
			in := validPayment()
			set(in, value)
			got, err := createPayment(t, in, testConsentOptions())
			require.NoError(t, err, "%s: %q", text, value)
			encoded, err := json.Marshal(value)
			require.NoError(t, err)
			assert.Contains(t, string(got.Body), string(encoded))
		}
	}
}

// PSU-ID and PSU-Corporate-ID go with their type, IBAN, also when only the
// id is set. A type is not made up for an id that is not there.
func TestInitiation_psuIDTypeIsSent(t *testing.T) {
	const person, company = "UA413220010000026206347644036", "UA173220010000026002700000121"
	calls := map[string]func(*testing.T, InitiationOptions) (*capture, error){
		"CreatePayment": func(t *testing.T, opts InitiationOptions) (*capture, error) {
			return createPayment(t, validPayment(), opts)
		},
		"CreateConsent": func(t *testing.T, opts InitiationOptions) (*capture, error) {
			return createConsent(t, validConsent(), opts)
		},
	}
	tests := map[string]struct {
		psu                                      PSU
		id, idType, corporateID, corporateIDType []string
	}{
		"person":            {PSU{ID: person}, []string{person}, []string{"IBAN"}, nil, nil},
		"person with type":  {PSU{ID: person, IDType: "IBAN"}, []string{person}, []string{"IBAN"}, nil, nil},
		"company":           {PSU{CorporateID: company}, nil, nil, []string{company}, []string{"IBAN"}},
		"company with type": {PSU{CorporateID: company, CorporateIDType: "IBAN"}, nil, nil, []string{company}, []string{"IBAN"}},
		"both":              {PSU{ID: person, CorporateID: company}, []string{person}, []string{"IBAN"}, []string{company}, []string{"IBAN"}},
		"none":              {PSU{}, nil, nil, nil, nil},
	}
	for name, call := range calls {
		for test, tc := range tests {
			t.Run(name+"/"+test, func(t *testing.T) {
				opts := InitiationOptions{PSU: tc.psu}
				opts.PSU.IPAddress = "8.8.8.8"
				got, err := call(t, opts)
				require.NoError(t, err)
				assert.Equal(t, tc.id, got.Header.Values(HeaderPSUID))
				assert.Equal(t, tc.idType, got.Header.Values(HeaderPSUIDType))
				assert.Equal(t, tc.corporateID, got.Header.Values(HeaderPSUCorporateID))
				assert.Equal(t, tc.corporateIDType, got.Header.Values(HeaderPSUCorporateIDType))
			})
		}
	}
}

// The spec's max140Text: length is in characters, not in bytes.
func TestCreatePayment_creditorName(t *testing.T) {
	for name, value := range map[string]string{
		"one": "Ф", "140 letters": strings.Repeat("Ї", 140), "140 of four bytes": strings.Repeat("😀", 140),
	} {
		t.Run("sent/"+name, func(t *testing.T) {
			in := validPayment()
			in.Creditor.Name = value
			got, err := createPayment(t, in, testConsentOptions())
			require.NoError(t, err)
			assert.Contains(t, string(got.Body), value)
		})
	}
	for name, value := range map[string]string{
		"empty": "", "141 letters": strings.Repeat("Ї", 141), "141 bytes": strings.Repeat("a", 141),
	} {
		t.Run("refused/"+name, func(t *testing.T) {
			in := validPayment()
			in.Creditor.Name = value
			got, err := createPayment(t, in, testConsentOptions())
			refusesWithoutValue(t, err, got, "creditor.name", value)
		})
	}
}

// The seven values of the spec's creditorIdType.
func TestCreatePayment_creditorIDType(t *testing.T) {
	ids := map[CreditorIDType]string{
		"RNRCT": "3096889974", "PSPT": "АВ874562", "OT": "FE123456", "UNKN": "x", "USRC": "21133352", "TRAN": "x", "NA": "x",
	}
	for kind, id := range ids {
		t.Run("sent/"+string(kind), func(t *testing.T) {
			in := validPayment()
			in.Creditor.CreditorIDType, in.Creditor.CreditorID = kind, id
			got, err := createPayment(t, in, testConsentOptions())
			require.NoError(t, err)
			assert.Contains(t, string(got.Body), `"creditorIdType":"`+string(kind)+`"`)
		})
	}
	for _, kind := range []CreditorIDType{"", "NEW", "usrc", "USRC ", "UNKNOWN", "N/A"} {
		t.Run("refused/"+strconv.Quote(string(kind)), func(t *testing.T) {
			in := validPayment()
			in.Creditor.CreditorIDType = kind
			got, err := createPayment(t, in, testConsentOptions())
			refusesWithoutValue(t, err, got, "creditor.creditorIdType", string(kind))
		})
	}
}

// The forms the spec's description of creditorId gives.
func TestCreatePayment_creditorID(t *testing.T) {
	tests := []struct {
		kind    CreditorIDType
		good    []string
		refused []string
	}{
		{
			"USRC",
			[]string{"21133352", "00000001", "10000000"},
			[]string{"", "00000000", "2113335", "211333521", "2113335a", " 21133352", "21133352\n", "٢1133352", "2113 335"},
		},
		{
			"RNRCT",
			[]string{"3096889974", "0000000001"},
			[]string{"", "0000000000", "309688997", "30968899741", "309688997x", "3096889974 ", "21133352"},
		},
		{
			"PSPT",
			// The letters are Cyrillic. The spec does not refuse zeros here.
			[]string{"АВ874562", "ҐЇ000000", "ІЄ123456", "ЬЯ123456", "004992266", "000000000"},
			[]string{
				"", "AB874562", "АB874562", "ав874562", "Ав874562", "ЫВ874562", "ЁВ874562", "ЪВ874562", "ЭВ874562", "АВ87456", "АВ8745623", "А8745623",
				"АВС74562", "АВ 874562", "АВ-874562", "00499226", "0049922661", "АВ874562\n", "874562АВ",
			},
		},
		{
			"OT",
			[]string{"FE123456", "AZ000000"},
			[]string{"", "fe123456", "Fe123456", "F1234567", "FE12345", "FE1234567", "FEE12345", "ФЕ123456", "FE 123456", "004992266", "FE123456 "},
		},
		{"UNKN", []string{"x", "anything at all", "00000000"}, []string{""}},
		{"TRAN", []string{"x", "anything at all", "00000000"}, []string{""}},
		{"NA", []string{"x", "anything at all", "00000000"}, []string{""}},
	}
	for _, tc := range tests {
		for _, id := range tc.good {
			t.Run(string(tc.kind)+"/sent/"+id, func(t *testing.T) {
				in := validPayment()
				in.Creditor.CreditorIDType, in.Creditor.CreditorID = tc.kind, id
				got, err := createPayment(t, in, testConsentOptions())
				require.NoError(t, err)
				assert.Contains(t, string(got.Body), `"creditorId":"`+id+`"`)
			})
		}
		for _, id := range tc.refused {
			t.Run(string(tc.kind)+"/refused/"+strconv.Quote(id), func(t *testing.T) {
				in := validPayment()
				in.Creditor.CreditorIDType, in.Creditor.CreditorID = tc.kind, id
				got, err := createPayment(t, in, testConsentOptions())
				refusesWithoutValue(t, err, got, "creditor.creditorId", id)
				assert.NotContains(t, err.Error(), "creditorIdType", "the type is right")
			})
		}
	}
}

// remittanceInformationUnstructured: minItems 1, maxItems 1, items of
// max420Text. The field is not required, and an empty list is not sent.
func TestCreatePayment_remittance(t *testing.T) {
	const field = "remittanceInformationUnstructured"
	for name, lines := range map[string][]string{
		"example": {"Оплата за послуги згідно рахунку 314415"}, "420 letters": {strings.Repeat("Ї", 420)},
		"nil": nil, "empty list": {},
	} {
		t.Run("sent/"+name, func(t *testing.T) {
			in := validPayment()
			in.RemittanceInformationUnstructured = lines
			got, err := createPayment(t, in, testConsentOptions())
			require.NoError(t, err)
			assert.Equal(t, len(lines) > 0, strings.Contains(string(got.Body), field))
		})
	}
	for name, lines := range map[string][]string{
		"421 letters": {strings.Repeat("Ї", 421)}, "two": {"purpose one", "purpose two"}, "two empty": {"", ""},
	} {
		t.Run("refused/"+name, func(t *testing.T) {
			in := validPayment()
			in.RemittanceInformationUnstructured = lines
			got, err := createPayment(t, in, testConsentOptions())
			refusesWithoutValue(t, err, got, field, lines[0])
		})
	}
}

// PSU-ID-Type and PSU-Corporate-ID-Type have the enum IBAN, so the ids are
// IBANs.
func TestInitiation_psuIDs(t *testing.T) {
	calls := map[string]func(*testing.T, InitiationOptions) (*capture, error){
		"CreatePayment": func(t *testing.T, opts InitiationOptions) (*capture, error) {
			return createPayment(t, validPayment(), opts)
		},
		"CreateConsent": func(t *testing.T, opts InitiationOptions) (*capture, error) {
			return createConsent(t, validConsent(), opts)
		},
	}
	ids := map[string]func(*PSU) *string{
		HeaderPSUID:          func(p *PSU) *string { return &p.ID },
		HeaderPSUCorporateID: func(p *PSU) *string { return &p.CorporateID },
	}
	types := map[string]func(*PSU) *PSUIDType{
		HeaderPSUIDType:          func(p *PSU) *PSUIDType { return &p.IDType },
		HeaderPSUCorporateIDType: func(p *PSU) *PSUIDType { return &p.CorporateIDType },
	}
	for name, call := range calls {
		for header, of := range ids {
			for _, id := range goodIBANs {
				t.Run(name+"/"+header+"/sent/"+id, func(t *testing.T) {
					opts := testConsentOptions()
					*of(&opts.PSU) = id
					got, err := call(t, opts)
					require.NoError(t, err)
					assert.Equal(t, id, got.Header.Get(header))
				})
			}
			for _, id := range badIBANs {
				t.Run(name+"/"+header+"/refused/"+strconv.Quote(id), func(t *testing.T) {
					opts := testConsentOptions()
					*of(&opts.PSU) = id
					got, err := call(t, opts)
					refusesWithoutValue(t, err, got, header+" must", id)
				})
			}
		}
		for header, of := range types {
			for _, kind := range []PSUIDType{"iban", "IBAN ", "MSISDN", " "} {
				t.Run(name+"/"+header+"/refused/"+strconv.Quote(string(kind)), func(t *testing.T) {
					opts := testConsentOptions()
					*of(&opts.PSU) = kind
					got, err := call(t, opts)
					requireRefused(t, err, got, header)
				})
			}
		}
		// None of the four headers is required.
		t.Run(name+"/left out", func(t *testing.T) {
			got, err := call(t, InitiationOptions{PSU: PSU{IPAddress: "8.8.8.8"}})
			require.NoError(t, err)
			for _, header := range []string{HeaderPSUID, HeaderPSUIDType, HeaderPSUCorporateID, HeaderPSUCorporateIDType} {
				assert.NotContains(t, got.Header, http.CanonicalHeaderKey(header))
			}
		})
	}
}

// The spec's enum of the path parameter: credit-transfers,
// instant-credit-transfers.
func TestPaymentProduct_everyCall(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(*Client, PaymentProduct) error{
		"CreatePayment": func(c *Client, p PaymentProduct) error {
			_, err := c.CreatePayment(ctx, p, validPayment(), testConsentOptions())

			return err
		},
		"Payment":       func(c *Client, p PaymentProduct) error { _, err := c.Payment(ctx, p, "p1"); return err },
		"PaymentStatus": func(c *Client, p PaymentProduct) error { _, err := c.PaymentStatus(ctx, p, "p1"); return err },
		"CancelPayment": func(c *Client, p PaymentProduct) error { return c.CancelPayment(ctx, p, "p1") },
		"StartPaymentAuthorisation": func(c *Client, p PaymentProduct) error {
			_, err := c.StartPaymentAuthorisation(ctx, p, "p1", AuthorisationOptions{})

			return err
		},
		"PaymentAuthorisations": func(c *Client, p PaymentProduct) error {
			_, err := c.PaymentAuthorisations(ctx, p, "p1")

			return err
		},
		"PaymentAuthorisationStatus": func(c *Client, p PaymentProduct) error {
			_, err := c.PaymentAuthorisationStatus(ctx, p, "p1", "a1")

			return err
		},
	}
	statuses := map[string]int{
		"CreatePayment": http.StatusCreated, "StartPaymentAuthorisation": http.StatusCreated, "CancelPayment": http.StatusNoContent,
	}
	for name, call := range calls {
		status := http.StatusOK
		if s, ok := statuses[name]; ok {
			status = s
		}
		body := everyRequiredField
		if status == http.StatusNoContent {
			body = ""
		}
		for _, product := range []PaymentProduct{"credit-transfers", "instant-credit-transfers"} {
			t.Run(name+"/sent/"+string(product), func(t *testing.T) {
				cli, last := newTestClient(t, jsonHandler(status, body))
				require.NoError(t, call(cli, product))
				got := last()
				assert.True(t, strings.HasPrefix(got.Path+"/", "/ext/v2/payments/"+string(product)+"/"), got.Path)
			})
		}
		for _, product := range []PaymentProduct{
			"sepa-credit-transfers", "Credit-Transfers", "credit-transfers ", "credit-transfers/x", "credit", " ",
		} {
			t.Run(name+"/refused/"+strconv.Quote(string(product)), func(t *testing.T) {
				cli, last := newTestClient(t, jsonHandler(status, body))
				requireRefused(t, call(cli, product), last(), "paymentProduct")
			})
		}
		for _, product := range []PaymentProduct{"", ".", ".."} {
			t.Run(name+"/empty/"+strconv.Quote(string(product)), func(t *testing.T) {
				cli, last := newTestClient(t, jsonHandler(status, body))
				require.ErrorIs(t, call(cli, product), ErrEmptyID)
				assert.Empty(t, last().Method)
			})
		}
	}
}

// The spec's enum of the query parameter: booked, pending, both.
func TestTransactions_bookingStatus(t *testing.T) {
	read := func(t *testing.T, status BookingStatus) (*capture, error) {
		cli, last := newTestClient(t, jsonHandler(http.StatusOK, everyRequiredField))
		_, err := cli.Transactions(context.Background(), "a1", TransactionsOptions{
			AccountOptions: AccountOptions{ConsentID: "c1"}, BookingStatus: status,
		})

		return last(), err
	}
	for _, status := range []BookingStatus{"booked", "pending", "both"} {
		got, err := read(t, status)
		require.NoError(t, err)
		assert.Equal(t, []string{string(status)}, got.Query["bookingStatus"])
	}
	for _, status := range []BookingStatus{"Booked", "booked ", "information", "all", "booked,pending", " "} {
		got, err := read(t, status)
		requireRefused(t, err, got, "bookingStatus")
	}
}

// X-Request-ID is format: uuid, which gives no version.
func TestRequestID_isUUID(t *testing.T) {
	good := []string{
		"99391c7e-ad88-49ec-a2ad-99ddcb1f7721", // the spec's example
		"99391C7E-AD88-49EC-A2AD-99DDCB1F7721",
		"00000000-0000-0000-0000-000000000000", "ffffffff-ffff-ffff-ffff-ffffffffffff",
		"018f3c6e-7b1a-7c3d-9e4f-0123456789ab",
	}
	refused := []string{
		"trace-1", " ", "99391c7ead8849eca2ad99ddcb1f7721", "{99391c7e-ad88-49ec-a2ad-99ddcb1f7721}",
		"urn:uuid:99391c7e-ad88-49ec-a2ad-99ddcb1f7721", "99391c7e-ad88-49ec-a2ad-99ddcb1f772",
		"99391c7e-ad88-49ec-a2ad-99ddcb1f77211", "9939-1c7ead88-49ec-a2ad-99ddcb1f7721", "99391c7e-ad88-49ec-a2ad99ddcb1f7721",
		"99391c7ead88-49ec-a2ad-99ddcb1f7721",
		"99391c7g-ad88-49ec-a2ad-99ddcb1f7721", "99391c7e_ad88_49ec_a2ad_99ddcb1f7721",
		" 99391c7e-ad88-49ec-a2ad-99ddcb1f7721", "99391c7e-ad88-49ec-a2ad-99ddcb1f7721\n",
	}
	ways := map[string]func(t *testing.T, id string) (*capture, error){
		"pinned": func(t *testing.T, id string) (*capture, error) {
			cli, last := newTestClient(t, jsonHandler(http.StatusOK, everyRequiredField))
			_, err := cli.ConsentStatus(ContextWithRequestID(context.Background(), id), "c1")

			return last(), err
		},
		"generated": func(t *testing.T, id string) (*capture, error) {
			cli, last := newTestClient(t, jsonHandler(http.StatusOK, everyRequiredField),
				monobank.WithAuth(RequestIDAuth{NewRequestID: func() string { return id }}))
			_, err := cli.ConsentStatus(context.Background(), "c1")

			return last(), err
		},
		"on the request": func(t *testing.T, id string) (*capture, error) {
			r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			r.Header.Set(HeaderRequestID, id)
			err := RequestIDAuth{}.SetAuth(r)
			if err != nil {
				return &capture{}, err
			}

			return &capture{Header: r.Header}, nil
		},
	}
	for name, way := range ways {
		for _, id := range good {
			t.Run(name+"/sent/"+id, func(t *testing.T) {
				got, err := way(t, id)
				require.NoError(t, err)
				assert.Equal(t, id, got.Header.Get(HeaderRequestID))
			})
		}
		for _, id := range refused {
			t.Run(name+"/refused/"+strconv.Quote(id), func(t *testing.T) {
				got, err := way(t, id)
				refusesWithoutValue(t, err, got, HeaderRequestID, id)
			})
		}
	}
	// A generator that gives nothing is refused; an empty id in the context
	// is no id, so one is generated.
	got, err := ways["generated"](t, "")
	requireRefused(t, err, got, HeaderRequestID)
	got, err = ways["pinned"](t, "")
	require.NoError(t, err)
	assert.Len(t, got.Header.Get(HeaderRequestID), 36)
}

func validCertificateRequest() *CertificateRequest {
	return &CertificateRequest{
		Organization:  `ТОВ "Фінтех Сервіс"`,
		ContactPerson: "Іваненко Іван Іванович",
		Phone:         "+380501234567",
		Email:         "test@example.com",
		Description:   "Інтеграція з Open Banking API для надання послуг агрегації рахунків",
		EDRPOU:        "12345678",
		CSRPEM:        testCSR(),
	}
}

// Every field of the application is required; the limits are the spec's
// maxLength, in characters. csrPem has none.
func TestRequestTestCertificate_limits(t *testing.T) {
	request := func(t *testing.T, in *CertificateRequest) (*capture, error) {
		cli, last := newTestClient(t, jsonHandler(http.StatusCreated, `{"status":"pending"}`))
		_, err := cli.RequestTestCertificate(context.Background(), in)

		return last(), err
	}
	fields := []struct {
		name string
		most int
		of   func(*CertificateRequest) *string
	}{
		{"organization", 500, func(in *CertificateRequest) *string { return &in.Organization }},
		{"contactPerson", 200, func(in *CertificateRequest) *string { return &in.ContactPerson }},
		{"phone", 50, func(in *CertificateRequest) *string { return &in.Phone }},
		{"email", 200, func(in *CertificateRequest) *string { return &in.Email }},
		{"description", 2000, func(in *CertificateRequest) *string { return &in.Description }},
		{"edrpou", 10, func(in *CertificateRequest) *string { return &in.EDRPOU }},
		{"csrPem", 0, func(in *CertificateRequest) *string { return &in.CSRPEM }},
	}
	for _, f := range fields {
		t.Run(f.name+"/blank", func(t *testing.T) {
			for _, blank := range blanks() {
				in := validCertificateRequest()
				*f.of(in) = blank
				got, err := request(t, in)
				requireRefusedAs(t, err, got, f.name+" must not be blank")
			}
		})
		if f.most == 0 {
			t.Run(f.name+"/no limit", func(t *testing.T) {
				in := validCertificateRequest()
				*f.of(in) += strings.Repeat("\n", 5000)
				_, err := request(t, in)
				require.NoError(t, err)
			})

			continue
		}
		t.Run(f.name+"/longest", func(t *testing.T) {
			in := validCertificateRequest()
			*f.of(in) = strings.Repeat("Ї", f.most)
			got, err := request(t, in)
			require.NoError(t, err)
			assert.Contains(t, string(got.Body), *f.of(in))
		})
		t.Run(f.name+"/too long", func(t *testing.T) {
			in := validCertificateRequest()
			*f.of(in) = strings.Repeat("a", f.most+1)
			got, err := request(t, in)
			refusesWithoutValue(t, err, got, f.name, *f.of(in))
			assert.Contains(t, err.Error(), strconv.Itoa(f.most))
		})
	}
}

// The CSR names the application, so a blank one is refused as an empty id
// is. Another one is sent as it is: the desk looks it up by this text.
func TestTestCertificateStatus_blankCSR(t *testing.T) {
	status := func(t *testing.T, csr string) (*capture, error) {
		cli, last := newTestClient(t, jsonHandler(http.StatusOK, `{"status":"pending"}`))
		_, err := cli.TestCertificateStatus(context.Background(), csr)

		return last(), err
	}
	for _, blank := range blanks() {
		got, err := status(t, blank)
		require.ErrorIs(t, err, ErrEmptyID, "%q", blank)
		require.Empty(t, got.Method, "nothing may be sent")
	}
	for _, csr := range []string{testCSR(), testCSR() + "\n"} {
		got, err := status(t, csr)
		require.NoError(t, err)
		var sent map[string]string
		require.NoError(t, json.Unmarshal(got.Body, &sent))
		assert.Equal(t, map[string]string{"csrPem": csr}, sent)
	}
}

// The earlier sentinels and #427's checks come before the new ones.
func TestConstraints_order(t *testing.T) {
	ctx := context.Background()
	c := unreachableClient(t)

	_, err := c.CreatePayment(ctx, "x", nil, InitiationOptions{})
	require.ErrorIs(t, err, ErrNilRequest)
	_, err = c.CreatePayment(ctx, "x", &CreatePaymentRequest{}, InitiationOptions{})
	require.ErrorIs(t, err, ErrMissingPSUIPAddress)
	_, err = c.CreateConsent(ctx, &CreateConsentRequest{}, InitiationOptions{})
	require.ErrorIs(t, err, ErrMissingPSUIPAddress)
	_, err = c.Payment(ctx, "x", "")
	require.ErrorIs(t, err, ErrEmptyID)
	_, err = c.PaymentAuthorisationStatus(ctx, "x", "p1", "")
	require.ErrorIs(t, err, ErrEmptyID)
	_, err = c.Transactions(ctx, "a1", TransactionsOptions{BookingStatus: "x"})
	require.ErrorIs(t, err, ErrMissingConsentID)
	_, err = c.RequestTestCertificate(ctx, nil)
	require.ErrorIs(t, err, ErrNilRequest)
	// The request id is looked at last, when the request is ready to go.
	_, err = c.ConsentStatus(ContextWithRequestID(ctx, "x"), "")
	require.ErrorIs(t, err, ErrEmptyID)
}

// Each step mends the fault the step before reported, so the errors come in
// the order the godoc of the method gives.
func TestConstraints_fieldOrder(t *testing.T) {
	type step struct {
		field string // the fault that is reported
		mend  func()
	}
	run := func(t *testing.T, steps []step, call func() (*capture, error)) {
		t.Helper()
		for _, s := range steps {
			got, err := call()
			requireRefused(t, err, got, ": "+s.field+" must")
			s.mend()
		}
		_, err := call()
		require.NoError(t, err)
	}
	opts := InitiationOptions{
		PSU:            PSU{ID: "x", IDType: "x", CorporateID: "x", CorporateIDType: "x", IPAddress: "x"},
		TPPRedirectURI: "x",
	}
	optionSteps := func(o *InitiationOptions) []step {
		return []step{
			{HeaderTPPRedirectURI, func() { o.TPPRedirectURI = "" }},
			{HeaderPSUIPAddress, func() { o.PSU.IPAddress = "8.8.8.8" }},
			{HeaderPSUID, func() { o.PSU.ID = "" }},
			{HeaderPSUIDType, func() { o.PSU.IDType = "" }},
			{HeaderPSUCorporateID, func() { o.PSU.CorporateID = "" }},
			{HeaderPSUCorporateIDType, func() { o.PSU.CorporateIDType = "" }},
		}
	}

	t.Run("CreatePayment", func(t *testing.T) {
		opts := opts
		in := &CreatePaymentRequest{
			CreditorAccount:                   PaymentAccountReference{Currency: "x"},
			DebtorAccount:                     PaymentAccountReference{IBAN: "x", Currency: "x"},
			RemittanceInformationUnstructured: []string{" "},
		}
		run(t, append([]step{
			{"instructedAmount.currency", func() { in.InstructedAmount.Currency = "UAH" }},
			{"instructedAmount.amount", func() { in.InstructedAmount.Value = "1" }},
			{"creditorAccount.iban", func() { in.CreditorAccount.IBAN = "UA173220010000026002700000121" }},
			{"creditorAccount.currency", func() { in.CreditorAccount.Currency = "" }},
			{"creditor.name", func() { in.Creditor.Name = "x" }},
			{"creditor.creditorIdType", func() { in.Creditor.CreditorIDType = CreditorUnknown }},
			{"creditor.creditorId", func() { in.Creditor.CreditorID = "x" }},
			{"debtorAccount.iban", func() { in.DebtorAccount.IBAN = "" }},
			{"debtorAccount.currency", func() { in.DebtorAccount.Currency = "" }},
			{"remittanceInformationUnstructured", func() { in.RemittanceInformationUnstructured = nil }},
		}, optionSteps(&opts)...), func() (*capture, error) { return createPayment(t, in, opts) })
	})
	t.Run("CreateConsent", func(t *testing.T) {
		opts := opts
		bad := func() []AccountAccessRights {
			return []AccountAccessRights{{Account: Account{IBAN: "x", Currency: "x"}, Rights: []AccessRight{}}}
		}
		in := &CreateConsentRequest{Access: AccountAccess{Cards: bad(), Payments: bad(), Savings: bad(), Loans: bad()}}
		var steps []step
		for _, group := range []string{"cards", "payments", "savings", "loans"} {
			entry, field := &accessGroups[group](&in.Access)[0], "access."+group+"[0]."
			steps = append(steps,
				step{field + "account.iban", func() { entry.Account.IBAN = "" }},
				step{field + "account.currency", func() { entry.Account.Currency = "" }},
				step{field + "rights", func() { entry.Rights = []AccessRight{AccessBalances} }},
			)
		}
		steps = append(steps,
			step{"consentType", func() { in.ConsentType = ConsentDetailed }},
			step{"validTo", func() { in.ValidTo = validConsent().ValidTo }},
			step{"frequencyPerDay", func() { in.FrequencyPerDay = 1 }},
		)
		run(t, append(steps, optionSteps(&opts)...), func() (*capture, error) { return createConsent(t, in, opts) })
	})
	t.Run("RequestTestCertificate", func(t *testing.T) {
		in := &CertificateRequest{}
		run(t, []step{
			{"organization", func() { in.Organization = "x" }},
			{"contactPerson", func() { in.ContactPerson = "x" }},
			{"phone", func() { in.Phone = "x" }},
			{"email", func() { in.Email = "x" }},
			{"description", func() { in.Description = "x" }},
			{"edrpou", func() { in.EDRPOU = "x" }},
			{"csrPem", func() { in.CSRPEM = testCSR() }},
		}, func() (*capture, error) {
			cli, last := newTestClient(t, jsonHandler(http.StatusCreated, `{"status":"pending"}`))
			_, err := cli.RequestTestCertificate(context.Background(), in)

			return last(), err
		})
	})
}

// readForm is one form of the spec read by hand, one rune class at a time,
// independent of the regular expressions of the SDK.
func readForm(s string, classes ...string) bool {
	runes := []rune(s)
	if len(runes) != len(classes) {
		return false
	}
	for i, class := range classes {
		if !strings.ContainsRune(class, runes[i]) {
			return false
		}
	}

	return true
}

func FuzzForms(f *testing.F) {
	const (
		digits    = "0123456789"
		latin     = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
		ukrainian = "АБВГҐДЕЄЖЗИІЇЙКЛМНОПРСТУФХЦЧШЩЬЮЯ"
		anyCase   = digits + latin + "abcdefghijklmnopqrstuvwxyz"
		hex       = digits + "abcdefABCDEF"
	)
	for _, list := range [][]string{goodIBANs, badIBANs, {
		"", "21133352", "3096889974", "АВ874562", "AB874562", "FE123456", "004992266", "00000000", "0000000000",
		"99391c7e-ad88-49ec-a2ad-99ddcb1f7721", "99391c7ead8849eca2ad99ddcb1f7721",
		" ", whiteSpace, " x ", "\u200b", strings.Repeat("Ї", 140), strings.Repeat("Ї", 141), strings.Repeat("Ї", 421),
	}} {
		for _, s := range list {
			f.Add(s)
		}
	}
	times := func(class string, n int) []string { return slices.Repeat([]string{class}, n) }
	uuid := slices.Concat(times(hex, 8), []string{"-"}, times(hex, 4), []string{"-"}, times(hex, 4), []string{"-"},
		times(hex, 4), []string{"-"}, times(hex, 12))

	f.Fuzz(func(t *testing.T, s string) {
		iban := s == ""
		for n := 1; n <= 30 && !iban; n++ {
			iban = readForm(s, slices.Concat(times(latin, 2), times(digits, 2), times(anyCase, n))...)
		}
		blank := true
		for _, r := range s {
			blank = blank && strings.ContainsRune(whiteSpace, r)
		}
		length := len([]rune(s))
		notZeros := strings.Trim(s, "0") != ""
		letters := func(class string) bool { return readForm(s, slices.Concat(times(class, 2), times(digits, 6))...) }
		want := map[string]bool{
			"iban":  iban,
			"uuid":  readForm(s, uuid...),
			"USRC":  readForm(s, times(digits, 8)...) && notZeros,
			"RNRCT": readForm(s, times(digits, 10)...) && notZeros,
			"PSPT":  letters(ukrainian) || readForm(s, times(digits, 9)...),
			"OT":    letters(latin),
			"UNKN":  !blank,
			"name":  !blank && length <= 140,
			"line":  !blank && length <= 420,
			"csr":   !blank,
		}
		for form, ok := range want {
			var err error
			switch form {
			case "iban":
				err = checkIBAN("f", s)
			case "uuid":
				err = checkRequestID(s)
			case "name":
				err = Creditor{Name: s, CreditorIDType: CreditorUnknown, CreditorID: "x"}.check()
			case "line":
				err = checkRemittance([]string{s})
			case "csr":
				in := validCertificateRequest()
				in.CSRPEM = s
				err = in.check()
			default:
				creditor := Creditor{Name: "n", CreditorIDType: CreditorIDType(form), CreditorID: s}
				err = creditor.check()
			}
			if (err == nil) != ok {
				t.Fatalf("%s %q: error %v, want accepted %v", form, s, err, ok)
			}
			if len(s) > 12 && err != nil && strings.Contains(err.Error(), s) {
				t.Fatalf("%s %q: the error holds the value: %v", form, s, err)
			}
		}
	})
}

// An error of the application's own transport that matches ErrEmptyResponse is
// not the empty answer that this call takes for a success.
func TestRequestTestCertificate_foreignErrEmptyResponse(t *testing.T) {
	foreign := fmt.Errorf("mine: %w", monobank.ErrEmptyResponse)
	for name, answer := range map[string]func(*http.Request) (*http.Response, error){
		"not sent": func(*http.Request) (*http.Response, error) { return nil, foreign },
		"body": func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusCreated, Header: http.Header{}, Body: io.NopCloser(iotest.ErrReader(foreign)), Request: r}, nil
		},
	} {
		cli := NewSandbox(monobank.WithHTTPDoer(certDoer(answer)))
		_, err := cli.RequestTestCertificate(t.Context(), validCertificateRequest())
		require.ErrorIs(t, err, monobank.ErrEmptyResponse, name)
	}
}

type certDoer func(*http.Request) (*http.Response, error)

func (f certDoer) Do(r *http.Request) (*http.Response, error) { return f(r) }
