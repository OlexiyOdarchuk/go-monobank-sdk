package openbanking

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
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
	// The spec does not require the IBAN of an account.
	t.Run("left out", func(t *testing.T) {
		in := validPayment()
		in.CreditorAccount.IBAN, in.DebtorAccount.IBAN = "", ""
		got, err := createPayment(t, in, testConsentOptions())
		require.NoError(t, err)
		assert.NotContains(t, string(got.Body), `"iban"`)
	})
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
// field is required and has no minimum of elements.
func TestCreateConsent_rights(t *testing.T) {
	for group, of := range accessGroups {
		for i := range 2 {
			field := "access." + group + "[" + strconv.Itoa(i) + "].rights"
			for name, tc := range map[string]struct {
				rights []AccessRight
				field  string
			}{
				"nil":            {nil, field},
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
			for name, rights := range map[string][]AccessRight{
				"accountDetails": {"accountDetails"}, "balances": {"balances"}, "transactions": {"transactions"},
				"all": {"accountDetails", "balances", "transactions"}, "empty list": {},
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

// What the spec leaves open goes to the bank: no account at all, and a
// frequencyPerDay without a minimum.
func TestCreateConsent_leftToTheBank(t *testing.T) {
	in := validConsent()
	in.Access, in.FrequencyPerDay = AccountAccess{}, 0
	_, err := createConsent(t, in, testConsentOptions())
	require.NoError(t, err)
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
		body := `{}`
		if status == http.StatusNoContent {
			body = ""
		}
		for _, product := range []PaymentProduct{"credit-transfers", "instant-credit-transfers"} {
			t.Run(name+"/sent/"+string(product), func(t *testing.T) {
				cli, got := newTestClient(t, jsonHandler(status, body))
				require.NoError(t, call(cli, product))
				assert.True(t, strings.HasPrefix(got.Path+"/", "/ext/v2/payments/"+string(product)+"/"), got.Path)
			})
		}
		for _, product := range []PaymentProduct{
			"sepa-credit-transfers", "Credit-Transfers", "credit-transfers ", "credit-transfers/x", "credit", " ",
		} {
			t.Run(name+"/refused/"+strconv.Quote(string(product)), func(t *testing.T) {
				cli, got := newTestClient(t, jsonHandler(status, body))
				requireRefused(t, call(cli, product), got, "paymentProduct")
			})
		}
		for _, product := range []PaymentProduct{"", ".", ".."} {
			t.Run(name+"/empty/"+strconv.Quote(string(product)), func(t *testing.T) {
				cli, got := newTestClient(t, jsonHandler(status, body))
				require.ErrorIs(t, call(cli, product), ErrEmptyID)
				assert.Empty(t, got.Method)
			})
		}
	}
}

// The spec's enum of the query parameter: booked, pending, both.
func TestTransactions_bookingStatus(t *testing.T) {
	read := func(t *testing.T, status BookingStatus) (*capture, error) {
		cli, got := newTestClient(t, jsonHandler(http.StatusOK, `{}`))
		_, err := cli.Transactions(context.Background(), "a1", TransactionsOptions{
			AccountOptions: AccountOptions{ConsentID: "c1"}, BookingStatus: status,
		})

		return got, err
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
			cli, got := newTestClient(t, jsonHandler(http.StatusOK, `{}`))
			_, err := cli.ConsentStatus(ContextWithRequestID(context.Background(), id), "c1")

			return got, err
		},
		"generated": func(t *testing.T, id string) (*capture, error) {
			got := &capture{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got.Method, got.Header = r.Method, r.Header.Clone()
				jsonHandler(http.StatusOK, `{}`)(w, r)
			}))
			t.Cleanup(srv.Close)
			cli := New(monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
				monobank.WithAuth(RequestIDAuth{NewRequestID: func() string { return id }}))
			t.Cleanup(func() { _ = cli.Close() })
			_, err := cli.ConsentStatus(context.Background(), "c1")

			return got, err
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
		CSRPEM:        "LS0tLS1CRUdJTi...",
	}
}

// Every field of the application is required; the limits are the spec's
// maxLength, in characters. csrPem has none.
func TestRequestTestCertificate_limits(t *testing.T) {
	request := func(t *testing.T, in *CertificateRequest) (*capture, error) {
		cli, got := newTestClient(t, jsonHandler(http.StatusCreated, `{"status":"pending"}`))
		_, err := cli.RequestTestCertificate(context.Background(), in)

		return got, err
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
		t.Run(f.name+"/empty", func(t *testing.T) {
			in := validCertificateRequest()
			*f.of(in) = ""
			got, err := request(t, in)
			requireRefused(t, err, got, f.name)
		})
		if f.most == 0 {
			t.Run(f.name+"/no limit", func(t *testing.T) {
				in := validCertificateRequest()
				*f.of(in) = strings.Repeat("a", 5000)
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
		notZeros := strings.Trim(s, "0") != ""
		letters := func(class string) bool { return readForm(s, slices.Concat(times(class, 2), times(digits, 6))...) }
		want := map[string]bool{
			"iban":  iban,
			"uuid":  readForm(s, uuid...),
			"USRC":  readForm(s, times(digits, 8)...) && notZeros,
			"RNRCT": readForm(s, times(digits, 10)...) && notZeros,
			"PSPT":  letters(ukrainian) || readForm(s, times(digits, 9)...),
			"OT":    letters(latin),
			"UNKN":  s != "",
		}
		for form, ok := range want {
			var err error
			switch form {
			case "iban":
				err = checkIBAN("f", s)
			case "uuid":
				err = checkRequestID(s)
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
