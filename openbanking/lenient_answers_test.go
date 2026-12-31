package openbanking

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The server asks for a certificate of another authority than the client's.
func TestNewMTLS_certificateOfAnUnnamedAuthority(t *testing.T) {
	certPEM, keyPEM := selfSignedPEM(t)
	var seenCN atomic.Value
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCN.Store(r.TLS.PeerCertificates[0].Subject.CommonName)
		jsonHandler(http.StatusOK, `{"consentStatus":"valid"}`)(w, r)
	}))
	otherPEM, _ := selfSignedPEM(t)
	block, _ := pem.Decode(otherPEM)
	other, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	other.RawSubject = []byte("\x30\x00") // an empty name, unlike the client's issuer
	named := x509.NewCertPool()
	named.AddCert(other)
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, ClientCAs: named, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: pemCertificate, Bytes: srv.Certificate().Raw})

	cli, err := NewMTLS(MTLSConfig{CertPEM: certPEM, KeyPEM: keyPEM, RootCAsPEM: caPEM}, monobank.WithBaseURL(srv.URL))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	_, err = cli.ConsentStatus(t.Context(), "c1")
	require.NoError(t, err)
	assert.Equal(t, "openbanking-test", seenCN.Load())
}

// _links of another shape leaves only the links out.
func TestCreates_oddLinks(t *testing.T) {
	type links struct{ start, redirect, status *Href }
	calls := []struct {
		name, required string
		call           func(*Client) (string, links, error)
	}{
		{"CreateConsent", `"consentId":"new1"`, func(c *Client) (string, links, error) {
			out, err := c.CreateConsent(t.Context(), validConsent(), testConsentOptions())

			return out.ConsentID, links{start: out.Links.StartAuthorisation}, err
		}},
		{"StartConsentAuthorisation", `"scaStatus":"started","authorisationId":"new1"`, func(c *Client) (string, links, error) {
			out, err := c.StartConsentAuthorisation(t.Context(), "c1")

			return out.AuthorisationID, links{redirect: out.Links.SCARedirect, status: out.Links.SCAStatus}, err
		}},
		{"CreatePayment", `"transactionStatus":"RCVD","paymentId":"new1"`, func(c *Client) (string, links, error) {
			out, err := c.CreatePayment(t.Context(), CreditTransfers, validPayment(), testConsentOptions())

			return out.PaymentID, links{start: out.Links.StartAuthorisation}, err
		}},
		{"StartPaymentAuthorisation", `"scaStatus":"started","authorisationId":"new1"`, func(c *Client) (string, links, error) {
			out, err := c.StartPaymentAuthorisation(t.Context(), CreditTransfers, "p1", AuthorisationOptions{})

			return out.AuthorisationID, links{redirect: out.Links.SCARedirect, status: out.Links.SCAStatus}, err
		}},
	}
	for _, tc := range calls {
		for value, want := range map[string]string{
			`{"scaRedirect":null}`: "", `{"scaStatus":{"href":" "}}`: "", `null`: "", `5`: "", `"https://ob/x"`: "", `[{"href":"https://ob/x"}]`: "", `{}`: "",
			`{"startAuthorisation":5,"scaStatus":[]}`:                                                               "",
			`{"startAuthorisation":{"href":{}},"scaStatus":{}}`:                                                     "",
			`{"startAuthorisation":"https://ob/x","scaRedirect":"https://ob/x","scaStatus":"https://ob/x"}`:         "https://ob/x",
			`{"startAuthorisation":{"href":"/x"},"scaRedirect":{"href":"/x"},"scaStatus":{"href":"/x"},"self":[1]}`: "/x",
		} {
			t.Run(tc.name+"/"+value, func(t *testing.T) {
				cli, _ := newTestClient(t, jsonHandler(http.StatusCreated, `{"_links":`+value+`,`+tc.required+`}`))
				id, got, err := tc.call(cli)
				require.NoError(t, err)
				assert.Equal(t, "new1", id)
				var href *Href
				if want != "" {
					href = &Href{Href: want}
				}
				if tc.name == "CreateConsent" || tc.name == "CreatePayment" {
					assert.Equal(t, links{start: href}, got)
				} else {
					assert.Equal(t, links{redirect: href, status: href}, got)
				}
			})
		}
	}
}

// Without the link the customer cannot be sent anywhere, so one that came and
// cannot be read is an error. The authorisation exists all the same, and
// its id is in no error text.
func TestStartAuthorisation_unreadableRedirect(t *testing.T) {
	calls := map[string]func(*Client) (*StartAuthorisationResponse, error){
		"consent": func(c *Client) (*StartAuthorisationResponse, error) {
			return c.StartConsentAuthorisation(t.Context(), "c1")
		},
		"payment": func(c *Client) (*StartAuthorisationResponse, error) {
			return c.StartPaymentAuthorisation(t.Context(), CreditTransfers, "p1", AuthorisationOptions{})
		},
	}
	for name, call := range calls {
		for _, link := range []string{`{}`, `{"href":""}`, `{"href":" "}`, `{"href":null}`, `{"href":5}`, `""`, `5`, `[]`, `["https://ob/x"]`} {
			body := `{"authorisationId":"SECRET-id","scaStatus":"started","_links":{"scaRedirect":` + link + `,"scaStatus":{"href":"/s"}}}`
			cli, _ := newTestClient(t, jsonHandler(http.StatusCreated, body))
			got, err := call(cli)
			var accepted *AcceptedError
			require.ErrorAs(t, err, &accepted, "%s %s", name, link)
			require.ErrorIs(t, err, monobank.ErrEmptyResponse)
			require.ErrorContains(t, err, "_links.scaRedirect")
			assert.Equal(t, body, string(accepted.Body))
			assert.Equal(t, &StartAuthorisationResponse{
				AuthorisationID: "SECRET-id", SCAStatus: SCAStarted, Links: AuthorisationLinks{SCAStatus: &Href{Href: "/s"}},
			}, got)
		}
		for _, body := range []string{
			`{"authorisationId":"SECRET-id"`, `{"authorisationId":"SECRET-id`, `{"authorisationId":["SECRET-id"],"scaStatus":"started"}`,
			`{"authorisationId":"SECRET-id"}`, `{"authorisationId":"SECRET-id","scaStatus":5}`, `"SECRET-id"`,
			`{"authorisationId":"SECRET-id","scaStatus":"started","errCode":"X"}`,
			`{"authorisationId":"SECRET-id","scaStatus":"started","_links":{"scaRedirect":{}}}`,
		} {
			cli, _ := newTestClient(t, jsonHandler(http.StatusCreated, body))
			got, err := call(cli)
			require.Error(t, err, body)
			assert.NotContains(t, err.Error(), "SECRET-id")
			assert.NotContains(t, fmt.Sprintf("%+v %#v %s", got, got, got), "SECRET-id")
		}
	}
}

func TestBalances_currency(t *testing.T) {
	for currency, ok := range map[string]bool{"UAH": true, "uah": false, "UAHX": false, "UA": false, "980": false, " UAH": false, "ГРН": false} {
		cli, _ := newTestClient(t, jsonHandler(http.StatusOK,
			`{"account":{},"balances":[{"balanceAmount":{"currency":"`+currency+`","amount":"1"},"balanceType":"x"}]}`))
		got, err := cli.Balances(t.Context(), "a1", AccountOptions{ConsentID: "c1"})
		if ok {
			require.NoError(t, err)
			assert.Len(t, got.Balances, 1)

			continue
		}
		require.EqualError(t, err, ErrUnreadableRow.Error()+": balances[0] has no readable balanceAmount", currency)
		assert.Empty(t, got.Balances)
	}
}

func TestAccounts_rows(t *testing.T) {
	const good = `{"resourceId":"r1","iban":"UA41","currency":"UAH","product":"black","balances":[` +
		`{"balanceAmount":{"currency":"UAH","amount":"100.02"},"balanceType":"interimAvailable","creditLimitIncluded":true}]}`
	balance := Balance{Amount{"UAH", "100.02"}, BalanceInterimAvailable, true}
	first := AccountDetails{ResourceID: "r1", IBAN: "UA41", Currency: "UAH", Product: "black", Balances: []Balance{balance}}
	for name, tc := range map[string]struct {
		row  string
		want *AccountDetails // nil if the row is left out
		says string          // of the error, "" for none
	}{
		"no resourceId":        {`{"iban":"UA42SECRET","currency":"UAH"}`, nil, "accounts[1] has no resourceId"},
		"resourceId null":      {`{"resourceId":null}`, nil, "accounts[1] has no resourceId"},
		"resourceId blank":     {`{"resourceId":" "}`, nil, "accounts[1] has no resourceId"},
		"resourceId an object": {`{"resourceId":{"a":"SECRET"}}`, nil, "accounts[1] has no resourceId"},
		"null":                 {`null`, nil, "accounts[1] is not an object"},
		"text":                 {`"SECRET"`, nil, "accounts[1] is not an object"},
		"odd fields": {`{"resourceId":"r2","iban":5,"currency":[],"product":{},"extra":1}`,
			&AccountDetails{ResourceID: "r2", IBAN: "5"}, ""},
		"no currency":   {`{"resourceId":"r2"}`, &AccountDetails{ResourceID: "r2"}, ""},
		"balances null": {`{"resourceId":"r2","balances":null}`, &AccountDetails{ResourceID: "r2"}, ""},
		"no balances":   {`{"resourceId":"r2","balances":[]}`, &AccountDetails{ResourceID: "r2", Balances: []Balance{}}, ""},
		"balances not a list": {`{"resourceId":"r2","balances":{"a":"SECRET"}}`,
			&AccountDetails{ResourceID: "r2"}, "accounts[1].balances is not a list"},
		"one bad balance": {`{"resourceId":"r2","balances":[{"balanceAmount":{"currency":"UAH","amount":"SECRET"}},` +
			`{"balanceAmount":{"currency":"UAH","amount":"100.02"},"balanceType":"interimAvailable","creditLimitIncluded":true}]}`,
			&AccountDetails{ResourceID: "r2", Balances: []Balance{balance}}, "accounts[1].balances[0] has no readable balanceAmount"},
	} {
		t.Run(name, func(t *testing.T) {
			cli, _ := newTestClient(t, jsonHandler(http.StatusOK, `{"accounts":[`+good+`,`+tc.row+`,`+good+`]}`))
			got, err := cli.Accounts(t.Context(), AccountsOptions{AccountOptions: AccountOptions{ConsentID: "c1"}})
			want := AccountList{first}
			if tc.want != nil {
				want = append(want, *tc.want)
			}
			assert.Equal(t, append(want, first), got)
			if tc.says == "" {
				require.NoError(t, err)

				return
			}
			require.ErrorIs(t, err, ErrUnreadableRow)
			require.ErrorContains(t, err, tc.says)
			assert.NotContains(t, err.Error(), "SECRET")
		})
	}
}

func TestBalances_rows(t *testing.T) {
	const good = `{"balanceAmount":{"currency":"UAH","amount":"-1.005"},"balanceType":"interimAvailable"}`
	first := Balance{BalanceAmount: Amount{"UAH", "-1.005"}, BalanceType: BalanceInterimAvailable}
	const noAmount = "balances[1] has no readable balanceAmount"
	for row, tc := range map[string]struct {
		want *Balance
		says string
	}{
		`{"balanceType":"interimAvailable"}`:                  {nil, noAmount},
		`{"balanceAmount":null}`:                              {nil, noAmount},
		`{"balanceAmount":"100"}`:                             {nil, noAmount},
		`{"balanceAmount":{"currency":"UAH"}}`:                {nil, noAmount},
		`{"balanceAmount":{"currency":"UAH","amount":""}}`:    {nil, noAmount},
		`{"balanceAmount":{"currency":"UAH","amount":"1,5"}}`: {nil, noAmount},
		`{"balanceAmount":{"currency":"UAH","amount":{}}}`:    {nil, noAmount},
		`{"balanceAmount":{"amount":"1.5"}}`:                  {nil, noAmount},
		`{"balanceAmount":{"currency":980,"amount":"1.5"}}`:   {nil, noAmount},
		`5`:    {nil, "balances[1] is not an object"},
		`null`: {nil, "balances[1] is not an object"},
		`{"balanceAmount":{"currency":"UAH","amount":1.5},"balanceType":5}`:             {&Balance{BalanceAmount: Amount{"UAH", "1.5"}, BalanceType: "5"}, ""},
		`{"balanceAmount":{"currency":"UAH","amount":"0"},"creditLimitIncluded":null}`:  {&Balance{BalanceAmount: Amount{"UAH", "0"}}, ""},
		`{"balanceAmount":{"currency":"UAH","amount":"0"},"creditLimitIncluded":false}`: {&Balance{BalanceAmount: Amount{"UAH", "0"}}, ""},
		// Without it the amount may be read as the customer's own money.
		`{"balanceAmount":{"currency":"UAH","amount":"0"},"creditLimitIncluded":"yes"}`: {nil, "balances[1] has no readable creditLimitIncluded"},
	} {
		t.Run(row, func(t *testing.T) {
			cli, _ := newTestClient(t, jsonHandler(http.StatusOK,
				`{"account":{"iban":5,"currency":[]},"balances":[`+good+`,`+row+`,`+good+`]}`))
			got, err := cli.Balances(t.Context(), "a1", AccountOptions{ConsentID: "c1"})
			want := []Balance{first}
			if tc.want != nil {
				want = append(want, *tc.want)
			}
			assert.Equal(t, &BalancesResponse{Account: AccountReference{IBAN: "5"}, Balances: append(want, first)}, got)
			if tc.says == "" {
				require.NoError(t, err)

				return
			}
			require.ErrorIs(t, err, ErrUnreadableRow)
			assert.ErrorContains(t, err, tc.says)
		})
	}
}

// Of many bad rows the text names the first three.
func TestBalances_manyBadRows(t *testing.T) {
	cli, _ := newTestClient(t, jsonHandler(http.StatusOK, `{"account":{},"balances":[1,2,3,4,5]}`))
	got, err := cli.Balances(t.Context(), "a1", AccountOptions{ConsentID: "c1"})
	assert.Empty(t, got.Balances)
	assert.EqualError(t, err, ErrUnreadableRow.Error()+": balances[0] is not an object; balances[1] is not an object; "+
		"balances[2] is not an object; and 2 more")
}

func TestTestCertificateStatus_approvedWithoutCertificate(t *testing.T) {
	for _, body := range []string{
		`{"status":"approved"}`, `{"status":"approved","certificate":null}`, `{"status":"approved","certificate":" "}`,
	} {
		cli, _ := newTestClient(t, jsonHandler(http.StatusOK, body))
		got, err := cli.TestCertificateStatus(t.Context(), testCSR())
		require.ErrorIs(t, err, monobank.ErrEmptyResponse, body)
		require.ErrorContains(t, err, "no certificate")
		assert.Nil(t, got)
	}
	for _, body := range []string{`{"status":"pending"}`, `{"status":"rejected"}`, `{"status":"approved","certificate":"x"}`} {
		cli, _ := newTestClient(t, jsonHandler(http.StatusOK, body))
		_, err := cli.TestCertificateStatus(t.Context(), testCSR())
		require.NoError(t, err, body)
	}
}

// The spec asks for a request signed with ECDSA. The state of an application
// that was filed with another key can still be read.
func TestRequestTestCertificate_onlyECDSA(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	require.NoError(t, err)
	csr := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
	for _, given := range []string{csr, base64Of(csr)} {
		cli, last := newTestClient(t, csrAnswers)
		err := csrCalls["RequestTestCertificate"](t.Context(), cli, given)
		require.ErrorIs(t, err, ErrInvalidRequest)
		require.ErrorContains(t, err, "csrPem must have an ECDSA key")
		assert.Empty(t, last().Method, "nothing may be sent")
		require.NoError(t, csrCalls["TestCertificateStatus"](t.Context(), cli, given))
	}
}

// The consent id is only in the body.
func TestCreateConsent_errorTextHasNoID(t *testing.T) {
	const id = "SECRET-consent"
	for _, body := range []string{
		`{"consentId":"` + id + `"`, `{"consentId":"` + id, `{"consentId":["` + id + `"]}`, `{"consentId":"` + id + `","consentStatus":5}`,
		`{"consentId":"` + id + `","errCode":"X"}`, `"` + id + `"`,
	} {
		cli, _ := newTestClient(t, jsonHandler(http.StatusCreated, body))
		_, err := cli.CreateConsent(t.Context(), validConsent(), testConsentOptions())
		var accepted *AcceptedError
		require.ErrorAs(t, err, &accepted, body)
		assert.Equal(t, body, string(accepted.Body))
		assert.NotContains(t, err.Error(), id)
	}
}
