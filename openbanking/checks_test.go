package openbanking

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The five values are the enum of the spec's transactionStatus; the rest
// are not in it.
func TestTransactionStatus_finalAndDebited(t *testing.T) {
	tests := []struct {
		status         TransactionStatus
		final, debited bool
	}{
		{"RCVD", false, false},
		{"RJCT", true, false},
		{"ACSC", true, true},
		{"ACCC", true, true},
		{"CANC", true, false},
		{"", false, false},
		{"ACSP", false, false},
		{"PDNG", false, false},
		{"acsc", false, false},
		{"ACSC ", false, false},
	}
	for _, tc := range tests {
		t.Run(strconv.Quote(string(tc.status)), func(t *testing.T) {
			assert.Equal(t, tc.final, tc.status.IsFinal(), "IsFinal")
			assert.Equal(t, tc.debited, tc.status.IsDebited(), "IsDebited")
		})
	}
}

func validPayment() *CreatePaymentRequest {
	return &CreatePaymentRequest{
		InstructedAmount: Amount{Currency: "UAH", Value: "100.02"},
		CreditorAccount:  PaymentAccountReference{IBAN: "UA173220010000026002700000121", Currency: "UAH"},
		Creditor:         Creditor{Name: "ТОВ Ромашка", CreditorID: "12345678", CreditorIDType: CreditorUSRC},
		DebtorAccount:    PaymentAccountReference{IBAN: "UA413220010000026206347644036", Currency: "UAH"},
	}
}

func validConsent() *CreateConsentRequest {
	rights := func() []AccountAccessRights {
		one := AccountAccessRights{
			Account: Account{IBAN: "UA413220010000026206347644036", Currency: "UAH"},
			Rights:  []AccessRight{AccessBalances},
		}

		return []AccountAccessRights{one, one}
	}

	return &CreateConsentRequest{
		Access:          AccountAccess{Cards: rights(), Payments: rights(), Savings: rights(), Loans: rights()},
		ConsentType:     ConsentDetailed,
		FrequencyPerDay: 4,
	}
}

// requireRefused checks that err is a local refusal which names the field
// and that the fake bank saw nothing.
func requireRefused(t *testing.T, err error, got *capture, field string) {
	t.Helper()
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), field)
	assert.Empty(t, got.Method, "nothing may be sent")
}

func createPayment(t *testing.T, in *CreatePaymentRequest, opts InitiationOptions) (*capture, error) {
	t.Helper()
	cli, got := newTestClient(t, jsonHandler(http.StatusCreated, `{"transactionStatus":"RCVD","paymentId":"p1"}`))
	_, err := cli.CreatePayment(context.Background(), CreditTransfers, in, opts)

	return got, err
}

func createConsent(t *testing.T, in *CreateConsentRequest, opts InitiationOptions) (*capture, error) {
	t.Helper()
	cli, got := newTestClient(t, jsonHandler(http.StatusCreated, `{"consentStatus":"received","consentId":"c1"}`))
	_, err := cli.CreateConsent(context.Background(), in, opts)

	return got, err
}

// The spec's pattern of amount: -?[0-9]{1,14}(\.[0-9]{1,3})?
func TestCreatePayment_amountPattern(t *testing.T) {
	accepted := []string{
		"100.02", "1", "0", "-1", "-100.02", "0.1", "0.01", "0.001", "007", "1.000",
		"99999999999999", "99999999999999.999", "-99999999999999.999",
	}
	for _, value := range accepted {
		t.Run("sent/"+value, func(t *testing.T) {
			in := validPayment()
			in.InstructedAmount.Value = value
			got, err := createPayment(t, in, testConsentOptions())
			require.NoError(t, err)
			assert.Contains(t, string(got.Body), `"amount":"`+value+`"`, "sent as given")
		})
	}

	refused := []string{
		"", "-", ".", "-.5", ".5", "1.", "1.0000", "1.2345", "1.0001",
		"100000000000000", "-100000000000000", "000000000000001", "100000000000000.1",
		"+1", "--1", "1-", "- 1", " 1", "1 ", "1 000", "1\n", "\n1", "1\t", "1\x00",
		"1,5", "1.2.3", "1..2", "1.-2", "1e3", "0x1", "1_000", "NaN", "Inf", "ten",
		"１", "٣", "1.٣", "100.02 UAH", "\xff",
	}
	for _, value := range refused {
		t.Run("refused/"+strconv.Quote(value), func(t *testing.T) {
			in := validPayment()
			in.InstructedAmount.Value = value
			got, err := createPayment(t, in, testConsentOptions())
			requireRefused(t, err, got, "instructedAmount.amount")
		})
	}
}

// matchesAmount is the pattern read by hand, independent of the regular
// expression the SDK uses.
func matchesAmount(s string) bool {
	digits := func(part string, most int) bool {
		return part != "" && len(part) <= most && strings.Trim(part, "0123456789") == ""
	}
	whole, fraction, dot := strings.Cut(strings.TrimPrefix(s, "-"), ".")

	return digits(whole, 14) && (!dot || digits(fraction, 3))
}

// Every string of up to six characters of the alphabet, and every length
// of both parts around their limits.
func TestCheckPayment_amountProperty(t *testing.T) {
	check := func(value string) {
		in := validPayment()
		in.InstructedAmount.Value = value
		if ok := in.check() == nil; ok != matchesAmount(value) {
			t.Fatalf("%q: accepted %v, want %v", value, ok, !ok)
		}
	}
	var walk func(prefix string, left int)
	walk = func(prefix string, left int) {
		check(prefix)
		if left == 0 {
			return
		}
		for _, c := range "09-. \n" {
			walk(prefix+string(c), left-1)
		}
	}
	walk("", 6)
	for whole := range 17 {
		for fraction := range 6 {
			for _, sign := range []string{"", "-", "+"} {
				check(sign + strings.Repeat("9", whole))
				check(sign + strings.Repeat("9", whole) + "." + strings.Repeat("0", fraction))
			}
		}
	}
}

// badCurrencies do not match the spec's [A-Z]{3}.
var badCurrencies = []string{
	"uah", "Uah", "UAh", "uAH", "UA", "U", "UAHX", "980", "UA1", "U-H", " UAH", "UAH ", "U H", "UAH\n",
	"ГРН", "₴", "UA\x00", "@AH", "[AH", "   ", "UAHUAH",
}

func TestCreatePayment_currencies(t *testing.T) {
	fields := map[string]func(*CreatePaymentRequest) *string{
		"instructedAmount.currency": func(in *CreatePaymentRequest) *string { return &in.InstructedAmount.Currency },
		"creditorAccount.currency":  func(in *CreatePaymentRequest) *string { return &in.CreditorAccount.Currency },
		"debtorAccount.currency":    func(in *CreatePaymentRequest) *string { return &in.DebtorAccount.Currency },
	}
	for field, of := range fields {
		for _, code := range badCurrencies {
			t.Run(field+"/refused/"+strconv.Quote(code), func(t *testing.T) {
				in := validPayment()
				*of(in) = code
				got, err := createPayment(t, in, testConsentOptions())
				requireRefused(t, err, got, field)
			})
		}
		// The form only: a code the SDK does not know is the bank's to judge.
		for _, code := range []string{"UAH", "AAA", "ZZZ"} {
			t.Run(field+"/sent/"+code, func(t *testing.T) {
				in := validPayment()
				*of(in) = code
				_, err := createPayment(t, in, testConsentOptions())
				require.NoError(t, err)
			})
		}
	}

	// The spec does not require an account's currency, so an empty one is
	// left out of the body; the currency of the amount is required.
	t.Run("accounts without a currency", func(t *testing.T) {
		in := validPayment()
		in.CreditorAccount.Currency, in.DebtorAccount.Currency = "", ""
		got, err := createPayment(t, in, testConsentOptions())
		require.NoError(t, err)
		assert.Equal(t, 1, strings.Count(string(got.Body), `"currency"`))
	})
	t.Run("amount without a currency", func(t *testing.T) {
		in := validPayment()
		in.InstructedAmount.Currency = ""
		got, err := createPayment(t, in, testConsentOptions())
		requireRefused(t, err, got, "instructedAmount.currency")
	})
}

func TestCreateConsent_currencies(t *testing.T) {
	groups := map[string]func(*AccountAccess) []AccountAccessRights{
		"cards":    func(a *AccountAccess) []AccountAccessRights { return a.Cards },
		"payments": func(a *AccountAccess) []AccountAccessRights { return a.Payments },
		"savings":  func(a *AccountAccess) []AccountAccessRights { return a.Savings },
		"loans":    func(a *AccountAccess) []AccountAccessRights { return a.Loans },
	}
	for group, of := range groups {
		for i := range 2 {
			field := "access." + group + "[" + strconv.Itoa(i) + "].account.currency"
			for _, code := range badCurrencies {
				t.Run(field+"/refused/"+strconv.Quote(code), func(t *testing.T) {
					in := validConsent()
					of(&in.Access)[i].Account.Currency = code
					got, err := createConsent(t, in, testConsentOptions())
					requireRefused(t, err, got, field)
				})
			}
			t.Run(field+"/left out", func(t *testing.T) {
				in := validConsent()
				of(&in.Access)[i].Account.Currency = ""
				got, err := createConsent(t, in, testConsentOptions())
				require.NoError(t, err)
				assert.Equal(t, 7, strings.Count(string(got.Body), `"currency"`))
			})
		}
	}
}

// Each byte that a header or a URL parser may drop, at each place of the
// address. url.Parse alone lets a space through in the path, the query
// and the fragment, and every control character in the fragment.
func TestCheckRedirectURI_whitespaceAndControls(t *testing.T) {
	bad := []byte{' ', 0x7f}
	for b := range byte(0x20) {
		bad = append(bad, b)
	}
	require.Len(t, bad, 34)
	places := map[string][2]string{
		"start":        {"", "https://example.com/redirect"},
		"scheme":       {"ht", "tps://example.com/redirect"},
		"host":         {"https://exam", "ple.com/redirect"},
		"path":         {"https://example.com/re", "direct"},
		"query":        {"https://example.com/redirect?a=", "b"},
		"fragment":     {"https://example.com/redirect#a", "b"},
		"end":          {"https://example.com/redirect", ""},
		"fragment end": {"https://example.com/redirect#a", ""},
		"app path":     {"myapp:call", "back"},
		"alone":        {"", ""},
	}
	for name, place := range places {
		for _, b := range bad {
			uri := place[0] + string(rune(b)) + place[1]
			assert.ErrorIs(t, checkRedirectURI(uri), ErrInvalidRequest, "%s: %q", name, uri)
		}
	}
}

func TestCheckRedirectURI_absolute(t *testing.T) {
	accepted := []string{
		"", // no header is sent
		"https://example.com/redirect",
		"https://example.com",
		"HTTPS://EXAMPLE.COM/",
		"http://localhost:8080/cb?state=a%20b&x=1#done",
		"https://127.0.0.1/cb",
		"https://[::1]:8443/cb",
		"myapp://callback",
		"myapp:/callback",
		"com.example.app:callback",
		"https://example.com/оплата",
	}
	for _, uri := range accepted {
		assert.NoError(t, checkRedirectURI(uri), "%q", uri)
	}
	refused := []string{
		"payment/done", "/payment/done", "//example.com/done", "?a=1", "#a", "example.com", "example.com/done",
		"not a uri", "https", "://example.com", ":", "1app://callback", "ünï://callback",
		"https://", "https://#a", "https://?a=1", "https:///done", "https://:443/done", "https://user@/done",
		"https:example.com", "https:", "http://", "http:done", "HTTPS://",
		"https://example.com/%zz", "https://example.com:port/", "https://[::1/",
	}
	for _, uri := range refused {
		assert.ErrorIs(t, checkRedirectURI(uri), ErrInvalidRequest, "%q", uri)
	}
}

// The address may carry a state or a token of the caller's, so the error
// does not repeat any of it.
func TestRedirectURI_refusedBeforeSending(t *testing.T) {
	calls := map[string]func(*testing.T, InitiationOptions) (*capture, error){
		"CreatePayment": func(t *testing.T, opts InitiationOptions) (*capture, error) {
			return createPayment(t, validPayment(), opts)
		},
		"CreateConsent": func(t *testing.T, opts InitiationOptions) (*capture, error) {
			return createConsent(t, validConsent(), opts)
		},
	}
	for name, call := range calls {
		for _, uri := range []string{
			"s3cret/s3cret", "https://example.com/s3cret ", "https://example.com/s3cret#\ta",
			"https://s3cret:s3cret@example.com:s3cret/%zz", "https:///s3cret",
		} {
			t.Run(name+"/"+strconv.Quote(uri), func(t *testing.T) {
				opts := testConsentOptions()
				opts.TPPRedirectURI = uri
				got, err := call(t, opts)
				requireRefused(t, err, got, HeaderTPPRedirectURI)
				assert.NotContains(t, err.Error(), "s3cret")
				assert.NotContains(t, err.Error(), "example.com")
			})
		}
		t.Run(name+"/sent as given", func(t *testing.T) {
			opts := testConsentOptions()
			opts.TPPRedirectURI = "myapp://callback?state=a%20b"
			got, err := call(t, opts)
			require.NoError(t, err)
			assert.Equal(t, opts.TPPRedirectURI, got.Header.Get(HeaderTPPRedirectURI))
		})
		t.Run(name+"/left out", func(t *testing.T) {
			opts := testConsentOptions()
			opts.TPPRedirectURI = ""
			got, err := call(t, opts)
			require.NoError(t, err)
			assert.NotContains(t, got.Header, http.CanonicalHeaderKey(HeaderTPPRedirectURI))
		})
	}
}

// The spec's enum of TPP-SCA-Approach-Preference is REDIRECT, DECOUPLED.
func TestStartPaymentAuthorisation_preference(t *testing.T) {
	start := func(t *testing.T, preference SCAApproach) (*capture, error) {
		cli, got := newTestClient(t, jsonHandler(http.StatusCreated, `{"scaStatus":"started","authorisationId":"a1"}`))
		_, err := cli.StartPaymentAuthorisation(context.Background(), CreditTransfers, "p1",
			AuthorisationOptions{SCAApproachPreference: preference})

		return got, err
	}
	for _, preference := range []SCAApproach{"REDIRECT", "DECOUPLED"} {
		t.Run("sent/"+string(preference), func(t *testing.T) {
			got, err := start(t, preference)
			require.NoError(t, err)
			assert.Equal(t, string(preference), got.Header.Get(HeaderTPPSCAApproachPreference))
		})
	}
	for _, preference := range []SCAApproach{
		"EMBEDDED", "OAUTH", "redirect", "Decoupled", " REDIRECT", "REDIRECT ", "DECOUPLED\n", " ",
		"REDIRECT,DECOUPLED",
	} {
		t.Run("refused/"+strconv.Quote(string(preference)), func(t *testing.T) {
			got, err := start(t, preference)
			requireRefused(t, err, got, HeaderTPPSCAApproachPreference)
		})
	}
}

// The checks that were there before keep their sentinels when the new
// ones would refuse the call too.
func TestRequestChecks_order(t *testing.T) {
	ctx := context.Background()
	c := unreachableClient(t)
	bad := InitiationOptions{TPPRedirectURI: "x"}

	_, err := c.CreatePayment(ctx, "", &CreatePaymentRequest{}, bad)
	require.ErrorIs(t, err, ErrEmptyID)
	_, err = c.CreatePayment(ctx, CreditTransfers, nil, bad)
	require.ErrorIs(t, err, ErrNilRequest)
	_, err = c.CreatePayment(ctx, CreditTransfers, &CreatePaymentRequest{}, bad)
	require.ErrorIs(t, err, ErrMissingPSUIPAddress)
	_, err = c.CreateConsent(ctx, nil, bad)
	require.ErrorIs(t, err, ErrNilRequest)
	_, err = c.CreateConsent(ctx, &CreateConsentRequest{}, bad)
	require.ErrorIs(t, err, ErrMissingPSUIPAddress)
	_, err = c.StartPaymentAuthorisation(ctx, CreditTransfers, "", AuthorisationOptions{SCAApproachPreference: "x"})
	require.ErrorIs(t, err, ErrEmptyID)
}

// plainHTTP is an address nobody would call malformed.
var plainHTTP = regexp.MustCompile(`^https?://[a-z0-9]+(\.[a-z0-9]+)*(:[0-9]{1,4})?(/[A-Za-z0-9._~-]*)*$`)

// schemeFirst is the start of an absolute URI by RFC 3986, section 3.1.
var schemeFirst = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

func FuzzCheckRedirectURI(f *testing.F) {
	for _, uri := range []string{
		"", "https://example.com/redirect", " https://example.com/ ", "https://example.com/a\tb",
		"https://example.com/#a\nb", "https://example.com/\x7f", "https://", "https:///x", "https:x",
		"myapp://callback", "//example.com", "/done", "https://example.com/%zz", "https://[::1]:8443/",
	} {
		f.Add(uri)
	}
	const refusal = "openbanking: invalid request: TPP-Redirect-URI must be an absolute URI without spaces and control characters"

	f.Fuzz(func(t *testing.T, uri string) {
		err := checkRedirectURI(uri)
		if err != nil {
			// Property: the text is fixed, so it never holds the address.
			if err.Error() != refusal {
				t.Fatalf("%q: %v", uri, err)
			}
			if uri == "" || plainHTTP.MatchString(uri) {
				t.Fatalf("%q is refused", uri)
			}

			return
		}
		if uri == "" {
			return
		}
		// Property: what is accepted has a scheme and none of the bytes a
		// parser or a header may drop.
		if !schemeFirst.MatchString(uri) {
			t.Fatalf("%q is accepted without a scheme", uri)
		}
		for i := range len(uri) {
			if uri[i] <= ' ' || uri[i] == 0x7f {
				t.Fatalf("%q is accepted with byte %#x", uri, uri[i])
			}
		}
	})
}
