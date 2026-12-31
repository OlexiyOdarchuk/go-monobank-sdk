package openbanking

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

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

// started, finalised and failed are the enum of the spec's scaStatus.
func TestSCAStatus_final(t *testing.T) {
	for status, final := range map[SCAStatus]bool{
		"started": false, "finalised": true, "failed": true,
		"": false, "received": false, "exempted": false, "finalized": false, "Finalised": false, "failed ": false,
	} {
		assert.Equal(t, final, status.IsFinal(), "%q", status)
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
		ValidTo:         NewDate(time.Date(2024, 12, 31, 0, 0, 0, 0, time.UTC)),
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

// requireRefusedAs is requireRefused with the whole text of the error, so
// that nothing of the request can stand in it.
func requireRefusedAs(t *testing.T, err error, got *capture, text string) {
	t.Helper()
	require.ErrorIs(t, err, ErrInvalidRequest)
	require.EqualError(t, err, "openbanking: invalid request: "+text)
	assert.Empty(t, got.Method, "nothing may be sent")
}

func createPayment(t *testing.T, in *CreatePaymentRequest, opts InitiationOptions) (*capture, error) {
	t.Helper()
	cli, last := newTestClient(t, jsonHandler(http.StatusCreated, `{"transactionStatus":"RCVD","paymentId":"p1"}`))
	_, err := cli.CreatePayment(context.Background(), CreditTransfers, in, opts)

	return last(), err
}

func createConsent(t *testing.T, in *CreateConsentRequest, opts InitiationOptions) (*capture, error) {
	t.Helper()
	cli, last := newTestClient(t, jsonHandler(http.StatusCreated, `{"consentStatus":"received","consentId":"c1"}`))
	_, err := cli.CreateConsent(context.Background(), in, opts)

	return last(), err
}

// The spec's pattern of amount: -?[0-9]{1,14}(\.[0-9]{1,3})?, and a payment
// is of more than zero.
func TestCreatePayment_amountPattern(t *testing.T) {
	accepted := []string{
		"100.02", "1", "9", "0.1", "0.01", "0.001", "0.009", "10", "007", "1.000",
		"99999999999999", "99999999999999.999",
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
		"0", "00", "0.0", "0.00", "0.000", "00000000000000.000",
		"-0", "-0.00", "-1", "-100.02", "-0.001", "-99999999999999.999",
	}
	for _, value := range refused {
		t.Run("refused/"+strconv.Quote(value), func(t *testing.T) {
			in := validPayment()
			in.InstructedAmount.Value = value
			got, err := createPayment(t, in, testConsentOptions())
			requireRefused(t, err, got, "instructedAmount.amount")
			if len(value) > 3 {
				assert.NotContains(t, err.Error(), value)
			}
		})
	}
}

// A number the pattern allows is refused for what is wrong with it.
func TestCreatePayment_notMoreThanZero(t *testing.T) {
	for _, value := range []string{"0", "0.00", "-0", "-1", "-100.02"} {
		in := validPayment()
		in.InstructedAmount.Value = value
		_, err := createPayment(t, in, testConsentOptions())
		assert.EqualError(t, err, "openbanking: invalid request: instructedAmount.amount must be more than zero", value)
	}
}

// payable is the pattern read by hand, independent of the regular
// expression the SDK uses, without the sign and with a digit above zero.
func payable(s string) bool {
	digits := func(part string, most int) bool {
		return part != "" && len(part) <= most && strings.Trim(part, "0123456789") == ""
	}
	whole, fraction, dot := strings.Cut(s, ".")

	return digits(whole, 14) && (!dot || digits(fraction, 3)) && strings.Trim(s, "0.") != ""
}

// Every string of up to six characters of the alphabet, and every length
// of both parts around their limits.
func TestCheckPayment_amountProperty(t *testing.T) {
	check := func(value string) {
		in := validPayment()
		in.InstructedAmount.Value = value
		if ok := in.check() == nil; ok != payable(value) {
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
				check(sign + strings.Repeat("0", whole) + "." + strings.Repeat("0", fraction))
				check(sign + strings.Repeat("0", whole) + "." + strings.Repeat("0", fraction) + "1")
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
		"https://example.com:0/cb", "https://example.com:1/cb", "https://example.com:65535/cb",
		"https://example.com:00443/cb", "https://example.com:00089/cb", "https://example.com:/cb", "myapp://host:65535/cb",
		"myapp://callback",
		"myapp:/callback",
		"myapp:done", // RFC 8252, section 7.1: an app's own scheme needs no host
		"com.example.app:/oauth2redirect",
		"com.example.app:callback",
		"httpsx:done",
		"https://example.com/%41%4a%4A?a=%0a#%0A", "myapp:a%20b", "https://example.com/?a=%aF%Fa",
		"https://example.com/%D0%BE%D0%BF%D0%BB%D0%B0%D1%82%D0%B0", "https://xn--80aa.example/",
		"localhost:8080/cb", // localhost is read as the scheme
		"https://[::1]:8080/x", "https://user@[2001:db8::1]/x", "https://[2001:db8::1]", "myapp://[::1]/x",
		"https://user:p%40ss@example.com/x", "https://example.com/a@b@c", "https://example.com/?a=@@", "https://example.com#@@",
		"https://example.com/!$&'()*+,;=:@-._~", "myapp:a@b@c", "myapp://a@b@c/", "myapp://a@b@[::1]/x", "myapp://e%2Ecom/",
		"ws:done", "wss:///done", "ftp://a@b@c/", "wss://example.com/socket",
		"javascript:alert(1)", "file:///tmp/done", "data:text/plain,done",
	}
	for _, uri := range accepted {
		assert.NoError(t, checkRedirectURI(uri), "%q", uri)
	}
	refused := []string{
		"payment/done", "/payment/done", "//example.com/done", "?a=1", "#a", "example.com", "example.com/done",
		"not a uri", "https", "://example.com", ":", "1app://callback", "ünï://callback",
		"https://", "https://#a", "https://?a=1", "https:///done", "https://:443/done", "https://user@/done",
		"https:/example.com", "https:/done", "HTTPS:example.com", "HTTPS:///done", "hTTp:/done", "http:///done",
		"https://example.com/%", "https://example.com/%2", "https://example.com/%2g", "https://example.com/%g2",
		"https://example.com/?a=%", "https://example.com/?a=%2", "https://example.com/?a=%zz", "https://example.com/?a=%%20",
		"https://example.com/#%", "https://example.com/#%2x", "https://example.com/%20%2",
		"https://example.com/?a=%2g", "myapp:%2x", "myapp:%", "myapp:done%2", "myapp:%zz", "myapp://callback?a=%zz", "com.example.app:/oauth2redirect#%x1",
		"https:example.com", "https:", "http://", "http:done", "HTTPS://",
		`https:\\e.com`, `https://e.com\@other.example/`, `https://e.com/a\b`, `https://e.com/\x`,
		`https://e.com/?a=\`, `https://e.com/#\`, `myapp:a\b`, `\`,
		"https://e%2Ecom/", "https://e.com%2F/",
		"https://example.com/оплата", "https://e.com/\u0085x", "https://e\u00a0x.com/", "https://e.com/\xff",
		"https://оплата.example/", "https://e.com/?a=é", "https://e.com/#é", "https://e.com/\u0080", "myapp:é",
		"https://example.com:65536/cb", "https://example.com:99999", "https://[::1]:65536/cb",
		"https://example.com:99999999999999999999/cb", "http://example.com:65536/cb", "myapp://host:65536/cb",
		"https://example.com/%zz", "https://example.com:port/", "https://[::1/",
		"https://%D0%BE.example/", "https://user@e%2Ecom:443/", "https://example.com:%34/", "my%41app:done",
	}
	for _, uri := range refused {
		assert.ErrorIs(t, checkRedirectURI(uri), ErrInvalidRequest, "%q", uri)
	}
}

// What the error says of each rule, in the order the rules are checked. The
// Rust SDK checks them in the same order.
const (
	redirectASCII     = "must be ASCII: percent-encode other characters of the path and the query, and write the host in punycode"
	redirectControl   = "must not have spaces or control characters"
	redirectForbidden = "must not have a character RFC 3986 does not allow: \" < > ^ ` { | }"
	redirectBrackets  = "must not have [ or ] except around an IPv6 address as the host"
	redirectBackslash = "must not have a backslash"
	redirectAbsolute  = "must be an absolute URI, with a valid host if it has one and a port up to 65535"
	redirectEscape    = "must have two hex digits after every %"
	redirectAt        = "must not have more than one @ before the path (http and https)"
	redirectHost      = "must have // and a host after the scheme (http and https)"
	redirectHostPct   = "must not have a percent escape in the host (http and https)"
)

func TestCheckRedirectURI_firstRule(t *testing.T) {
	tests := map[string][]string{
		redirectASCII: {
			"https://e.com/é", "é", "https://e.com/\xff", "https://e.com/\u0080", " é", "\té<", "https://e.com/é|[\\%zz",
		},
		redirectControl: {
			" ", "https://e.com/a b", "https://e.com/\x7f", "https://e.com/\x00", "https://e.com/ <", "a b[", "https://e.com/ \\",
		},
		redirectForbidden: {
			`https://e.com/a"b`, "https://e.com/a<b", "https://e.com/a>b", "https://e.com/a^b", "https://e.com/a`b",
			"https://e.com/a{b", "https://e.com/a|b", "https://e.com/a}b", "https://e.com/a|b{c}",
			"https://e.com/?a=<", "https://e.com/#|", "https://a|b.com/", "https://a^b@e.com/", "myapp:a|b", "myapp://{x}", "ws:|",
			"|", "https://e.com/|[", `https://e.com/|\`,
		},
		redirectBrackets: {
			"https://e.com/a[1]", "https://e.com/?q=]", "https://e.com/#[", "https://[::1]]/x", "https://[[::1]/x", "https://[::1", "https://[::1/x]",
			"https://e.com[::1]/", "https://e[::1]/", "https://[::1]/[x]", "https://[::1]/]", "https://a[b]@e.com/", "https://[::1]@e.com/",
			"https://]::1[/", "https:[::1]", "https:/[::1]/", "[::1]", "//[::1]/x", "myapp:[x]", "myapp:/[::1]", "https://e.com/?//[::1]",
			`https://e.com/[\`,
		},
		redirectBackslash: {
			`\`, `https:\\e.com`, `https://e.com\@other.example/`, `myapp:a\b`, `https://e.com/\%zz`, `https://e.com:99999/\`,
		},
		redirectAbsolute: {
			"done", "/done", "//e.com/x", "?a=1", "#a", ":", "://e.com", "1app:x", "e.com/%zz", "/%zz", "my%41app:done",
			"https://e.com:65536/", "https://e.com:port/%zz", "https://e.com:%34/", "myapp://h:65536/", "https://a@b@c:65536/", "https://[x]/",
			"https://[1.2.3.4]/", "https://[]/", "https://[::1]x/", "https://[::1]:65536/",
		},
		redirectEscape: {
			"https://e.com/%zz", "https://e.com/%", "https://e.com/%4", "https://e.com/?%", "https://e.com/#%g1", "myapp:%zz", "myapp://h/%zz",
			"https://%zz/", "https://a@b@c/%zz", "https:///%zz", "https:%zz", "https://e%2Ecom/%", "https://%zz@e.com/",
		},
		redirectAt: {
			"https://a@b@c/", "http://a@b@e.com/done", "HTTPS://a@b@c", "https://a@@c/", "https://a@b@c@d?x", "https://a@b@/", "https://@@/", "https://a@b@e%2Ecom/",
		},
		redirectHost: {
			"https://", "https:", "https:e.com", "https:/e.com", "https:///e.com", "http:///done", "HTTP:e.com", "https://:443/x", "https://user@/x",
			"https://user@:443/x", "https://?a@b@c", "https:a@b@c", "https:%41",
		},
		redirectHostPct: {
			"https://e%2Ecom/", "https://user@e%2Ecom:443/", "https://%D0%BE.example/", "https://e.com%2F/", "HTTP://%41",
		},
	}
	for rule, uris := range tests {
		for _, uri := range uris {
			assert.EqualError(t, checkRedirectURI(uri), "openbanking: invalid request: TPP-Redirect-URI "+rule, "%q", uri)
		}
	}
}

// Each character RFC 3986 allows nowhere, at each place of an address, and
// the brackets, which it allows only around the address of the host.
func TestCheckRedirectURI_forbiddenEverywhere(t *testing.T) {
	for _, c := range "\"<>^`{|}[]\\" {
		for _, place := range [][2]string{
			{"", "https://e.com/"}, {"ht", "tps://e.com/"}, {"https:", "//e.com/"}, {"https://u", "ser@e.com/"}, {"https://e", ".com/"},
			{"https://e.com:4", "43/"}, {"https://e.com/a", "b"}, {"https://e.com/?a", "b"}, {"https://e.com/#a", "b"}, {"https://e.com/", ""},
			{"myapp:a", "b"}, {"myapp://a", "b/"}, {"wss://e.com/a", ""}, {"", ""},
		} {
			uri := place[0] + string(c) + place[1]
			assert.ErrorIs(t, checkRedirectURI(uri), ErrInvalidRequest, "%q", uri)
		}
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

// psuIPCalls is every call that sends PSU-IP-Address.
var psuIPCalls = map[string]func(t *testing.T, ip string) (*capture, error){
	"CreatePayment": func(t *testing.T, ip string) (*capture, error) {
		return createPayment(t, validPayment(), InitiationOptions{PSU: PSU{IPAddress: ip}})
	},
	"CreateConsent": func(t *testing.T, ip string) (*capture, error) {
		return createConsent(t, validConsent(), InitiationOptions{PSU: PSU{IPAddress: ip}})
	},
	"Accounts": func(t *testing.T, ip string) (*capture, error) {
		cli, last := newTestClient(t, jsonHandler(http.StatusOK, everyRequiredField))
		_, err := cli.Accounts(context.Background(),
			AccountsOptions{AccountOptions: AccountOptions{ConsentID: "c1", PSUIPAddress: ip}})

		return last(), err
	},
	"Balances": func(t *testing.T, ip string) (*capture, error) {
		cli, last := newTestClient(t, jsonHandler(http.StatusOK, everyRequiredField))
		_, err := cli.Balances(context.Background(), "a1", AccountOptions{ConsentID: "c1", PSUIPAddress: ip})

		return last(), err
	},
	"Transactions": func(t *testing.T, ip string) (*capture, error) {
		cli, last := newTestClient(t, jsonHandler(http.StatusOK, everyRequiredField))
		_, err := cli.Transactions(context.Background(), "a1", TransactionsOptions{
			AccountOptions: AccountOptions{ConsentID: "c1", PSUIPAddress: ip}, BookingStatus: BookingBooked,
		})

		return last(), err
	},
}

// The spec types the header as format: ipv4. An IPv4-mapped IPv6 address
// (RFC 4291, section 2.5.5.2) names an IPv4 one, so that one is sent.
func TestPSUIPAddress_form(t *testing.T) {
	sent := map[string]string{
		"203.0.113.7":              "203.0.113.7",
		"0.0.0.0":                  "0.0.0.0",
		"255.255.255.255":          "255.255.255.255",
		"::ffff:203.0.113.7":       "203.0.113.7",
		"::FFFF:203.0.113.7":       "203.0.113.7",
		"::ffff:cb00:7107":         "203.0.113.7",
		"0:0:0:0:0:ffff:cb00:7107": "203.0.113.7",
	}
	refused := []string{
		"2001:db8::7", "::1", "::", "::203.0.113.7", "64:ff9b::203.0.113.7", "::fffe:203.0.113.7",
		"fe80::1", "fe80::1%eth0", "::ffff:203.0.113.7%eth0", "203.0.113.7%eth0",
		"01.2.3.4", "1.2.3.04", "1.2.3.00", "::ffff:01.2.3.4",
		" 203.0.113.7", "203.0.113.7 ", "203.0.113.7\n", "\t203.0.113.7", " ",
		"256.0.0.1", "1.2.3", "1.2.3.4.5", "1.2.3.", "0x1.2.3.4", "16909060",
		"203.0.113.7:443", "[::1]", "[::ffff:203.0.113.7]", "203.0.113.0/24", "localhost", "unknown",
		"203.0.113.7, 198.51.100.1", "٢.0.0.1",
	}
	for name, call := range psuIPCalls {
		for ip, want := range sent {
			t.Run(name+"/sent/"+ip, func(t *testing.T) {
				got, err := call(t, ip)
				require.NoError(t, err)
				assert.Equal(t, []string{want}, got.Header.Values(HeaderPSUIPAddress))
			})
		}
		for _, ip := range refused {
			t.Run(name+"/refused/"+strconv.Quote(ip), func(t *testing.T) {
				got, err := call(t, ip)
				requireRefused(t, err, got, HeaderPSUIPAddress)
				if len(ip) > 1 {
					assert.NotContains(t, err.Error(), ip)
				}
			})
		}
	}
	// Optional for the account calls, required for the other two.
	for _, name := range []string{"Accounts", "Balances", "Transactions"} {
		got, err := psuIPCalls[name](t, "")
		require.NoError(t, err)
		assert.NotContains(t, got.Header, http.CanonicalHeaderKey(HeaderPSUIPAddress), name)
	}
	for _, name := range []string{"CreatePayment", "CreateConsent"} {
		got, err := psuIPCalls[name](t, "")
		require.ErrorIs(t, err, ErrMissingPSUIPAddress)
		assert.Empty(t, got.Method, name)
	}
}

// The spec's enum of TPP-SCA-Approach-Preference is REDIRECT, DECOUPLED.
func TestStartPaymentAuthorisation_preference(t *testing.T) {
	start := func(t *testing.T, preference SCAApproach) (*capture, error) {
		cli, last := newTestClient(t, jsonHandler(http.StatusCreated, `{"scaStatus":"started","authorisationId":"a1"}`))
		_, err := cli.StartPaymentAuthorisation(context.Background(), CreditTransfers, "p1",
			AuthorisationOptions{SCAApproachPreference: preference})

		return last(), err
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
	payment := validPayment()
	payment.DebtorAccount.Currency = "uah"
	_, err = c.CreatePayment(ctx, CreditTransfers, payment, bad)
	require.ErrorIs(t, err, ErrMissingPSUIPAddress)
	_, err = c.Balances(ctx, "", AccountOptions{PSUIPAddress: "x"})
	require.ErrorIs(t, err, ErrEmptyID)
	_, err = c.Accounts(ctx, AccountsOptions{AccountOptions: AccountOptions{PSUIPAddress: "x"}})
	require.ErrorIs(t, err, ErrMissingConsentID)
	_, err = c.Transactions(ctx, "a1", TransactionsOptions{AccountOptions: AccountOptions{ConsentID: "c1", PSUIPAddress: "x"}})
	require.ErrorIs(t, err, ErrMissingBookingStatus)
	_, err = c.CreateConsent(ctx, nil, bad)
	require.ErrorIs(t, err, ErrNilRequest)
	consent := validConsent()
	consent.Access.Cards[0].Account.Currency = "uah"
	_, err = c.CreateConsent(ctx, consent, bad)
	require.ErrorIs(t, err, ErrMissingPSUIPAddress)
	_, err = c.StartPaymentAuthorisation(ctx, CreditTransfers, "", AuthorisationOptions{SCAApproachPreference: "x"})
	require.ErrorIs(t, err, ErrEmptyID)
}

// plainHTTP is an address nobody would call malformed.
var plainHTTP = regexp.MustCompile(`^https?://[a-z0-9]+(\.[a-z0-9]+)*(:[0-9]{1,4})?(/[A-Za-z0-9._~-]*)*$`)

// schemeFirst is the start of an absolute URI by RFC 3986, section 3.1.
var schemeFirst = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

var (
	validEscape = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)
	webScheme   = regexp.MustCompile(`^(?i:https?):`)
	webHost     = regexp.MustCompile(`^(?i:https?)://[^/?#]`)
	bracketHost = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*://(?:[^/?#@]*@)*)\[[^][]*\]`)

	webBadAuthority = regexp.MustCompile(`^(?i:https?)://(?:[^/?#@]*@[^/?#@]*@|(?:[^/?#@]*@)?[^/?#@]*%[^/?#@]*(?:[/?#]|$))`)
)

func FuzzCheckRedirectURI(f *testing.F) {
	for _, uri := range []string{
		"", "https://example.com/redirect", " https://example.com/ ", "https://example.com/a\tb",
		"https://example.com/#a\nb", "https://example.com/\x7f", "https://", "https:///x", "https:x",
		"myapp:done", "com.example.app:/oauth2redirect", "https://example.com/?a=%zz", "myapp:%2",
		"myapp://callback", "//example.com", "/done", "https://example.com/%zz", "https://[::1]:8443/",
		"https://a@b@c/", "https://user@[2001:db8::1]/x", "https://e.com/a|b{c}", "https://e.com/a[1]", "https://e%2Ecom/", "wss:///x",
	} {
		f.Add(uri)
	}
	refusals := map[string]bool{}
	for _, rule := range []string{
		redirectASCII, redirectControl, redirectForbidden, redirectBrackets, redirectBackslash,
		redirectAbsolute, redirectEscape, redirectAt, redirectHost, redirectHostPct,
	} {
		refusals["openbanking: invalid request: TPP-Redirect-URI "+rule] = true
	}

	f.Fuzz(func(t *testing.T, uri string) {
		err := checkRedirectURI(uri)
		if err != nil {
			// Property: the texts are fixed, so they never hold the address.
			if !refusals[err.Error()] {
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
		// Property: every percent sign starts an escape.
		if strings.Contains(validEscape.ReplaceAllString(uri, ""), "%") {
			t.Fatalf("%q is accepted with a bad escape", uri)
		}
		// Property: http and https have // and something after it.
		if webScheme.MatchString(uri) && !webHost.MatchString(uri) {
			t.Fatalf("%q is accepted without a host", uri)
		}
		// Property: every byte is one RFC 3986 allows somewhere.
		for i := range len(uri) {
			if uri[i] <= ' ' || uri[i] >= 0x7f || strings.IndexByte("\"<>^`{|}\\", uri[i]) >= 0 {
				t.Fatalf("%q is accepted with byte %#x", uri, uri[i])
			}
		}
		// Property: brackets stand only around the host.
		if strings.ContainsAny(bracketHost.ReplaceAllString(uri, "$1"), "[]") {
			t.Fatalf("%q is accepted with a bracket outside the host", uri)
		}
		// Property: the authority of http and https has one @ at most and no
		// percent escape in the host.
		if webBadAuthority.MatchString(uri) {
			t.Fatalf("%q is accepted with that authority", uri)
		}
	})
}
