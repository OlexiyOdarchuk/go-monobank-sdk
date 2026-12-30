package business

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rules below are from the published corp-api spec: the "required"
// lists of CreatePaymentRequest, CreateSalaryRegistryRequest,
// SalaryRecipientModel, SubmitSalaryRegistryBatchRequest and
// SalaryRegistryBatchRecipientModel, "format: date" of the periods, and what
// the descriptions say about a person: a tax number or a document, not both.

// sentBody runs do against a fake server and returns the bodies it got.
func sentBody(t *testing.T, do func(c *Client) error) (bodies []string, err error) {
	t.Helper()
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b)+r.URL.RawQuery)
		if strings.HasSuffix(r.URL.Path, "/balances") {
			_, _ = w.Write([]byte(`[]`))

			return
		}
		_, _ = w.Write([]byte(`{"id":"id-1","registryState":"DONE"}`))
	})

	return bodies, do(c)
}

func requireNotSent(t *testing.T, want error, text string, do func(c *Client) error) {
	t.Helper()
	bodies, err := sentBody(t, do)
	require.ErrorIs(t, err, want)
	assert.Contains(t, err.Error(), text)
	assert.NotContains(t, err.Error(), "MARK", "the error does not repeat a value")
	assert.Empty(t, bodies, "a refused request is not sent")
}

// requireSentAs checks that in goes out as encoding/json writes it.
func requireSentAs(t *testing.T, in any, do func(c *Client) error) {
	t.Helper()
	want, err := json.Marshal(in)
	require.NoError(t, err)
	bodies, err := sentBody(t, do)
	require.NoError(t, err)
	require.Len(t, bodies, 1)
	assert.Equal(t, string(want), bodies[0])
}

func validPayment() PaymentRequest {
	return PaymentRequest{
		SenderIBAN:  "UA-from",
		Receiver:    PaymentReceiver{IBAN: "UA-to", EDRPOU: "123", Name: "X"},
		Destination: "test payment",
		Amount:      100,
		Currency:    "980",
	}
}

func validRecipient() SalaryRecipient {
	return SalaryRecipient{FullName: "Петренко П.", INN: "3096889974", IBAN: "UA2", Amount: 1}
}

func validRegistry() CreateSalaryRegistryRequest {
	return CreateSalaryRegistryRequest{
		RegistryName: "серпень", SenderIBAN: "UA1", SalaryRegistryType: "salary",
		From: "2025-08-01", To: "2025-08-31", Recipients: SalaryRecipients{validRecipient()},
	}
}

func validBatch() SubmitSalaryRegistryBatchRequest {
	return SubmitSalaryRegistryBatchRequest{
		RegistryReference: testRegistryReference, SenderIBAN: "UA1", SalaryRegistryType: "salary",
		From: "2025-08-01", To: "2025-08-31", Recipients: SalaryRecipients{validRecipient()},
	}
}

func TestPreparePayment_currency(t *testing.T) {
	send := func(currency string) (PaymentRequest, func(c *Client) error) {
		in := validPayment()
		in.Currency = currency

		return in, func(c *Client) error {
			_, err := c.PreparePayment(t.Context(), "key-1", &in)

			return err
		}
	}
	for _, currency := range []string{"", " ", "UAH", "840", "980 ", " 980", "0980", "MARK"} {
		_, do := send(currency)
		requireNotSent(t, ErrInvalidRequest, "currency must be 980", do)
	}
	in, do := send("980")
	requireSentAs(t, in, do)
}

func TestPreparePayment_keyCharacters(t *testing.T) {
	in := validPayment()
	send := func(key string) func(c *Client) error {
		return func(c *Client) error {
			_, err := c.PreparePayment(t.Context(), key, &in)

			return err
		}
	}
	for _, key := range []string{"MARK ", " MARK", "MA RK", "ключ", "MARK\t", "MARK\n1", "MARK\x7f", "MARK\u00a0", "MARK\xff", "   "} {
		requireNotSent(t, ErrInvalidRequest, "Idempotency-Key must have only visible ASCII characters", send(key))
	}
	// The first and the last visible character, and a UUID.
	for _, key := range []string{"!!!", "~~~", "a!~", "key-1", testSalaryKey, strings.Repeat("k", 256)} {
		requireSentAs(t, in, send(key))
	}
	// The length is still counted in characters, and first.
	requireNotSent(t, ErrInvalidRequest, "3 to 256 characters", send("ïï"))
}

func TestCreateSalaryRegistry_requiredFields(t *testing.T) {
	send := func(in CreateSalaryRegistryRequest) func(c *Client) error {
		return func(c *Client) error {
			_, err := c.CreateSalaryRegistry(t.Context(), testSalaryKey, &in)

			return err
		}
	}
	for _, tc := range []struct {
		text   string
		change func(*CreateSalaryRegistryRequest)
	}{
		{"registryName is empty or blank", func(r *CreateSalaryRegistryRequest) { r.RegistryName = "" }},
		{"registryName is empty or blank", func(r *CreateSalaryRegistryRequest) { r.RegistryName = " \t" }},
		{"senderIban is empty or blank", func(r *CreateSalaryRegistryRequest) { r.SenderIBAN = "" }},
		{"salaryRegistryType is empty or blank", func(r *CreateSalaryRegistryRequest) { r.SalaryRegistryType = " " }},
		{"from must be a date, YYYY-MM-DD", func(r *CreateSalaryRegistryRequest) { r.From = "" }},
		{"to must be a date, YYYY-MM-DD", func(r *CreateSalaryRegistryRequest) { r.To = "MARK" }},
		{"to is before from", func(r *CreateSalaryRegistryRequest) { r.To = "2025-07-31" }},
		{"recipients must not be empty", func(r *CreateSalaryRegistryRequest) { r.Recipients = nil }},
		{"recipients must not be empty", func(r *CreateSalaryRegistryRequest) { r.Recipients = SalaryRecipients{} }},
		{"recipient 1: iban is empty or blank", func(r *CreateSalaryRegistryRequest) { r.Recipients[0].IBAN = "" }},
		{"recipient 1: fullName is empty or blank", func(r *CreateSalaryRegistryRequest) { r.Recipients[0].FullName = " " }},
		{"recipient 2: fullName is empty or blank", func(r *CreateSalaryRegistryRequest) {
			r.Recipients = append(r.Recipients, SalaryRecipient{INN: "MARK", IBAN: "MARK", Amount: 1}, SalaryRecipient{Amount: 1})
		}},
	} {
		in := validRegistry()
		tc.change(&in)
		requireNotSent(t, ErrInvalidRequest, tc.text, send(in))
	}
	requireNotSent(t, ErrInvalidRequest, "", send(CreateSalaryRegistryRequest{}))
	requireSentAs(t, validRegistry(), send(validRegistry()))
	oneDay := validRegistry()
	oneDay.From, oneDay.SenderIBAN = oneDay.To, " UA1 "
	requireSentAs(t, oneDay, send(oneDay))
}

func TestSubmitSalaryRegistryBatch_requiredFields(t *testing.T) {
	send := func(in SubmitSalaryRegistryBatchRequest) func(c *Client) error {
		return func(c *Client) error {
			_, err := c.SubmitSalaryRegistryBatch(t.Context(), testSalaryKey, &in)

			return err
		}
	}
	for _, tc := range []struct {
		text   string
		change func(*SubmitSalaryRegistryBatchRequest)
	}{
		{"senderIban is empty or blank", func(r *SubmitSalaryRegistryBatchRequest) { r.SenderIBAN = " " }},
		{"salaryRegistryType is empty or blank", func(r *SubmitSalaryRegistryBatchRequest) { r.SalaryRegistryType = "" }},
		{"from must be a date, YYYY-MM-DD", func(r *SubmitSalaryRegistryBatchRequest) { r.From = "2025-02-30" }},
		{"to must be a date, YYYY-MM-DD", func(r *SubmitSalaryRegistryBatchRequest) { r.To = "" }},
		{"to is before from", func(r *SubmitSalaryRegistryBatchRequest) { r.From = "2025-09-01" }},
		{"recipient 1: iban is empty or blank", func(r *SubmitSalaryRegistryBatchRequest) { r.Recipients[0].IBAN = "\n" }},
	} {
		in := validBatch()
		tc.change(&in)
		requireNotSent(t, ErrInvalidRequest, tc.text, send(in))
	}
	empty := validBatch()
	empty.Recipients = nil
	requireNotSent(t, ErrBatchSize, "", send(empty))

	// registryName and fullName are not in the "required" lists of a batch.
	bare := validBatch()
	bare.Recipients[0].FullName = ""
	requireSentAs(t, bare, send(bare))
	named := validBatch()
	named.RegistryName, named.To = "серпень", named.From
	requireSentAs(t, named, send(named))
}

// The periods are "format: date": YYYY-MM-DD, a day that exists.
func TestAccountBalances_dates(t *testing.T) {
	send := func(from, to string) func(c *Client) error {
		return func(c *Client) error {
			_, err := c.AccountBalances(t.Context(), "UA1", from, to)

			return err
		}
	}
	for _, bad := range []string{
		"", "MARK", "2025-13-01", "2025-13-40", "2025-00-10", "2025-01-00", "2025-04-31", "2025-02-29", "1900-02-29",
		"2025-1-1", "25-01-01", "20250101", "2025/01/01", "01.01.2025", "2025-01-01 ", " 2025-01-01",
		"2025-01-01T00:00:00Z", "12025-01-01", "-025-01-01", "２０２５-01-01",
	} {
		requireNotSent(t, ErrInvalidRequest, "dateFrom must be a date, YYYY-MM-DD", send(bad, "2025-12-31"))
		requireNotSent(t, ErrInvalidRequest, "dateTo must be a date, YYYY-MM-DD", send("2025-01-01", bad))
	}
	requireNotSent(t, ErrInvalidRequest, "dateTo is before dateFrom", send("2025-01-02", "2025-01-01"))
	requireNotSent(t, ErrInvalidRequest, "dateTo is before dateFrom", send("2025-01-01", "2024-12-31"))
	for _, p := range [][2]string{
		{"2025-01-01", "2025-01-31"}, {"2025-01-01", "2025-01-01"}, {"2024-02-29", "2025-02-28"}, {"2000-02-29", "2099-12-31"},
	} {
		bodies, err := sentBody(t, send(p[0], p[1]))
		require.NoError(t, err)
		assert.Equal(t, []string{"dateFrom=" + p[0] + "&dateTo=" + p[1]}, bodies)
	}
}

type personFields struct {
	inn     string
	docType DocumentType
	number  string
	series  string
}

func TestPerson_taxNumberOrDocument(t *testing.T) {
	calls := map[string]func(p personFields) (in any, do func(c *Client) error){
		"CreateContact": func(p personFields) (any, func(c *Client) error) {
			in := &CreateContactRequest{FirstName: "Петро", INN: p.inn, DocumentType: p.docType, DocumentNumber: p.number, DocumentSeries: p.series}

			return in, func(c *Client) error { return c.CreateContact(t.Context(), in) }
		},
		"CreateSalaryRegistry": func(p personFields) (any, func(c *Client) error) {
			in := validRegistry()
			r := validRecipient()
			r.INN, r.DocumentType, r.DocumentNumber, r.DocumentSeries = p.inn, p.docType, p.number, p.series
			in.Recipients = append(in.Recipients, r)

			return &in, func(c *Client) error {
				_, err := c.CreateSalaryRegistry(t.Context(), testSalaryKey, &in)

				return err
			}
		},
		"SubmitSalaryRegistryBatch": func(p personFields) (any, func(c *Client) error) {
			in := validBatch()
			r := validRecipient()
			r.INN, r.DocumentType, r.DocumentNumber, r.DocumentSeries = p.inn, p.docType, p.number, p.series
			in.Recipients = append(in.Recipients, r)

			return &in, func(c *Client) error {
				_, err := c.SubmitSalaryRegistryBatch(t.Context(), testSalaryKey, &in)

				return err
			}
		},
		"SearchSalaryRegistryRecipients": func(p personFields) (any, func(c *Client) error) {
			in := &SearchSalaryRegistryRecipientRequest{RegistryReference: "r", INN: p.inn, DocumentType: p.docType, DocumentNumber: p.number, DocumentSeries: p.series}

			return in, func(c *Client) error {
				_, err := c.SearchSalaryRegistryRecipients(t.Context(), in)

				return err
			}
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				p    personFields
				text string
			}{
				{personFields{}, "inn or documentType and documentNumber is required"},
				{personFields{inn: "MARK", docType: IDCard, number: "MARK", series: "MARK"}, "inn and a document must not be given together"},
				{personFields{inn: "MARK", docType: IDCard}, "inn and a document must not be given together"},
				{personFields{inn: "MARK", number: "MARK"}, "inn and a document must not be given together"},
				{personFields{inn: "MARK", series: "MARK"}, "inn and a document must not be given together"},
				{personFields{inn: " "}, "inn is empty or blank"},
				{personFields{docType: IDCard}, "documentNumber is empty or blank"},
				{personFields{docType: IDCard, number: "\t"}, "documentNumber is empty or blank"},
				{personFields{number: "MARK"}, "documentType is empty or blank"},
				{personFields{docType: " ", number: "MARK"}, "documentType is empty or blank"},
				{personFields{series: "MARK"}, "documentType is empty or blank"},
			} {
				if strings.Contains(name, "Registry") && !strings.HasPrefix(name, "Search") {
					tc.text = "recipient 2: " + tc.text
				}
				_, do := call(tc.p)
				requireNotSent(t, ErrInvalidRequest, tc.text, do)
			}
			for _, p := range []personFields{
				{inn: "3096889974"},
				{inn: " 3096889974 "}, // only a value that is all blank is refused
				{docType: IDCard, number: "123456"},
				{docType: OldPassport, number: "123456", series: "АБ"},
				{docType: "NEW_TYPE", number: "1"},
			} {
				in, do := call(p)
				requireSentAs(t, in, do)
			}
		})
	}
}

func TestSaveWebhook_spacesPortsAndBlankCredentials(t *testing.T) {
	send := func(change func(*WebhookRequest)) func(c *Client) error {
		in := testWebhook()
		change(&in)

		return func(c *Client) error { return c.SaveWebhook(t.Context(), &in) }
	}
	for field, set := range map[string]func(*WebhookRequest, string){
		"Login":         func(w *WebhookRequest, v string) { w.Login = v },
		"TokenSecret":   func(w *WebhookRequest, v string) { w.TokenSecret = v },
		"SigningSecret": func(w *WebhookRequest, v string) { w.SigningSecret = v },
	} {
		for _, v := range []string{" ", "\t\n", "\u00a0"} {
			requireNotSent(t, ErrInvalidWebhook, field+": it is blank", send(func(w *WebhookRequest) { set(w, v) }))
		}
		_, err := sentBody(t, send(func(w *WebhookRequest) { set(w, " a b ") }))
		require.NoError(t, err, "spaces around or inside a value may be part of it")
	}
	for field, set := range map[string]func(*WebhookRequest, string){
		"TokenURL": func(w *WebhookRequest, v string) { w.TokenURL = v },
		"HookURL":  func(w *WebhookRequest, v string) { w.HookURL = v },
	} {
		for _, v := range []string{
			"https://mark.example/MARK ", "https://mark.example/MA RK", "https://mark.example/?q=MA RK", "https://mark.example/MARK\u00a0",
			"https://mark.example/MARK\u2003x",
		} {
			requireNotSent(t, ErrInvalidWebhook, field+": it has a space", send(func(w *WebhookRequest) { set(w, v) }))
		}
		for _, port := range []string{"0", "00", "65536", "99999", "4294967739", "99999999999999999999"} {
			requireNotSent(t, ErrInvalidWebhook, field+": the port must be 1 to 65535",
				send(func(w *WebhookRequest) { set(w, "https://mark.example:"+port+"/MARK") }))
		}
		for _, v := range []string{
			"https://a.example:1/x", "https://a.example:65535/x", "https://a.example:/x", "https://a.example/%20x+y", "https://[2001:db8::1]:8443/x",
		} {
			bodies, err := sentBody(t, send(func(w *WebhookRequest) { set(w, v) }))
			require.NoError(t, err, v)
			require.Len(t, bodies, 1)
			assert.Contains(t, bodies[0], v)
		}
	}
}

// YYYY-MM with the year 0000 names no month of pay.
func TestPayslipPeriod_yearZero(t *testing.T) {
	for _, period := range []string{"0000-01", "0000-12"} {
		requireNotSent(t, ErrInvalidRequest, "period must be YYYY-MM", func(c *Client) error {
			_, err := c.ImportStatus(t.Context(), period)

			return err
		})
	}
	require.NoError(t, checkPayslipPeriod("0001-01"))
	require.NoError(t, checkPayslipPeriod("1000-01"))
}
