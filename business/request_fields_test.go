package business

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The rules below are from the published corp-api spec: the "required"
// lists of CreatePaymentRequest, CreateSalaryRegistryRequest,
// SalaryRecipientModel, SubmitSalaryRegistryBatchRequest and
// SalaryRegistryBatchRecipientModel, "format: date" of the periods, and what
// each call says about a person. The batch: "Одержувач визначається або за
// inn, або за документом", and a row with both is stored with an error. The
// recipient search: 400 for neither, for both and for half a document.
// CreateContact and CreateSalaryRegistry: nothing.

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
		_, _ = w.Write([]byte(`{"id":"id-1","registryState":"DONE","recipients":[]}`))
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
		SenderIBAN:  "UA293220010000026000000000001",
		Receiver:    PaymentReceiver{IBAN: "UA213223130000026007233566001", EDRPOU: "123", Name: "X"},
		Destination: "test payment",
		Amount:      100,
		Currency:    "980",
	}
}

func validRecipient() SalaryRecipient {
	return SalaryRecipient{FullName: "Петренко П.", INN: "3096889974", IBAN: "UA213223130000026007233566001", Amount: 1}
}

func validRegistry() CreateSalaryRegistryRequest {
	return CreateSalaryRegistryRequest{
		RegistryName: "серпень", SenderIBAN: "UA293220010000026000000000001", SalaryRegistryType: "salary",
		From: "2025-08-01", To: "2025-08-31", Recipients: SalaryRecipients{validRecipient()},
	}
}

func validBatch() SubmitSalaryRegistryBatchRequest {
	return SubmitSalaryRegistryBatchRequest{
		RegistryReference: testRegistryReference, SenderIBAN: "UA293220010000026000000000001", SalaryRegistryType: "salary",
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

// The spec: a string of 3 to 256 characters, "Алгоритм створення такого
// ключа клієнт реалізує на свій розсуд". What HTTP would change (whitespace
// at the ends of a header value, RFC 9110 section 5.5) or cannot carry
// (control characters) is refused; any other key goes out byte for byte.
func TestPreparePayment_keyCharacters(t *testing.T) {
	in := validPayment()
	send := func(key string) func(c *Client) error {
		return func(c *Client) error {
			_, err := c.PreparePayment(t.Context(), key, &in)

			return err
		}
	}
	for _, key := range []string{"MARK ", " MARK", "MARK\t", "\nMARK", "MARK\u00a0", "\u2003MARK", "   "} {
		requireNotSent(t, ErrInvalidRequest, "Idempotency-Key must not have whitespace at its ends", send(key))
	}
	for _, key := range []string{"MA\tRK", "MA\nRK", "MA\r\nRK", "MARK\x00", "MARK\x7f", "MA\u0085RK", "MA\x1bRK"} {
		requireNotSent(t, ErrInvalidRequest, "Idempotency-Key must not have control characters", send(key))
	}
	for _, key := range []string{strings.Repeat("ї", 257), strings.Repeat("k", 257), "ïï", "k"} {
		requireNotSent(t, ErrInvalidRequest, "3 to 256 characters", send(key))
	}
	for _, key := range []string{
		"!!!", "key-1", testSalaryKey, strings.Repeat("k", 256),
		"рахунок 42 від 30.12.2026", "a  b", "№42", "a\u00a0b", strings.Repeat("ї", 256), "😀😀😀", "ab\xff",
	} {
		for name, start := range map[string]func(*testing.T, http.Handler) (string, *http.Client){
			"HTTP/1.1": func(t *testing.T, h http.Handler) (string, *http.Client) {
				srv := httptest.NewServer(h)
				t.Cleanup(srv.Close)

				return srv.URL, srv.Client()
			},
			"HTTP/2.0": func(t *testing.T, h http.Handler) (string, *http.Client) {
				srv := httptest.NewUnstartedServer(h)
				srv.EnableHTTP2 = true
				srv.StartTLS()
				t.Cleanup(srv.Close)

				return srv.URL, srv.Client()
			},
		} {
			var got []string
			url, hc := start(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, name, r.Proto)
				got = append(got, r.Header.Values("Idempotency-Key")...)
				_, _ = w.Write([]byte(`{"id":"id-1"}`))
			}))
			require.NoError(t, send(key)(New("test-token", monobank.WithBaseURL(url), monobank.WithHTTPClient(hc))), "%s %q", name, key)
			assert.Equal(t, []string{key}, got, name)
		}
	}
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
			r.Recipients = append(r.Recipients, SalaryRecipient{INN: "MARK", IBAN: testReceiverIBAN, Amount: 1}, SalaryRecipient{Amount: 1})
		}},
	} {
		in := validRegistry()
		tc.change(&in)
		requireNotSent(t, ErrInvalidRequest, tc.text, send(in))
	}
	requireNotSent(t, ErrInvalidRequest, "", send(CreateSalaryRegistryRequest{}))
	requireSentAs(t, validRegistry(), send(validRegistry()))
	oneDay := validRegistry()
	oneDay.From = oneDay.To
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
			_, err := c.AccountBalances(t.Context(), "UA293220010000026000000000001", from, to)

			return err
		}
	}
	for _, bad := range []string{
		"", "MARK", "2025-13-01", "2025-13-40", "2025-00-10", "2025-01-00", "2025-04-31", "2025-02-29", "1900-02-29",
		"2025-1-1", "25-01-01", "20250101", "2025/01/01", "01.01.2025", "2025-01-01 ", " 2025-01-01",
		"2025-01-01T00:00:00Z", "12025-01-01", "-025-01-01", "２０２５-01-01", "0000-01-01",
	} {
		requireNotSent(t, ErrInvalidRequest, "dateFrom must be a date, YYYY-MM-DD", send(bad, "2025-12-31"))
		requireNotSent(t, ErrInvalidRequest, "dateTo must be a date, YYYY-MM-DD", send("2025-01-01", bad))
	}
	requireNotSent(t, ErrInvalidRequest, "dateTo is before dateFrom", send("2025-01-02", "2025-01-01"))
	requireNotSent(t, ErrInvalidRequest, "dateTo is before dateFrom", send("2025-01-01", "2024-12-31"))
	for _, p := range [][2]string{
		{"2025-01-01", "2025-01-31"}, {"2025-01-01", "2025-01-01"}, {"2024-02-29", "2025-02-28"}, {"2000-02-29", "2099-12-31"}, {"0001-01-01", "9999-12-31"},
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
			// Only the batch and the search have a rule against both and
			// neither.
			strict := strings.HasPrefix(name, "S")
			row := ""
			if strings.HasSuffix(name, "Registry") || strings.HasSuffix(name, "Batch") {
				row = "recipient 2: "
			}
			for _, tc := range []struct {
				p    personFields
				text string
			}{
				{personFields{inn: " "}, "inn is empty or blank"},
				{personFields{docType: IDCard}, "documentNumber is empty or blank"},
				{personFields{docType: IDCard, number: "\t"}, "documentNumber is empty or blank"},
				{personFields{number: "MARK"}, "documentType is empty or blank"},
				{personFields{docType: " ", number: "MARK"}, "documentType is empty or blank"},
				{personFields{series: "MARK"}, "documentType is empty or blank"},
			} {
				_, do := call(tc.p)
				requireNotSent(t, ErrInvalidRequest, row+tc.text, do)
			}
			for _, tc := range []struct {
				p    personFields
				text string
			}{
				{personFields{}, "inn or documentType and documentNumber is required"},
				{personFields{inn: testINN, docType: IDCard, number: "MARK", series: "MARK"}, "inn and a document must not be given together"},
				{personFields{inn: testINN, docType: IDCard}, "inn and a document must not be given together"},
				{personFields{inn: testINN, number: "MARK"}, "inn and a document must not be given together"},
				{personFields{inn: testINN, series: "MARK"}, "inn and a document must not be given together"},
			} {
				in, do := call(tc.p)
				if strict {
					requireNotSent(t, ErrInvalidRequest, row+tc.text, do)
				} else {
					requireSentAs(t, in, do)
				}
			}
			if !strict {
				for _, p := range []personFields{{inn: testINN, number: " "}, {inn: testINN, docType: "\t"}, {inn: " ", docType: IDCard, number: "MARK"}} {
					_, do := call(p)
					requireNotSent(t, ErrInvalidRequest, "is empty or blank", do)
				}
			}
			for _, p := range []personFields{
				{inn: "3096889974"},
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

// 400 REGISTRY_IDENTIFIER_REQUIRED: neither registryId nor
// registryReference. An empty string counts as not given.
func TestSearchSalaryRegistryRecipients_registryRequired(t *testing.T) {
	send := func(id, reference string) (in *SearchSalaryRegistryRecipientRequest, do func(c *Client) error) {
		in = &SearchSalaryRegistryRecipientRequest{RegistryID: id, RegistryReference: reference, INN: "3096889974"}

		return in, func(c *Client) error {
			_, err := c.SearchSalaryRegistryRecipients(t.Context(), in)

			return err
		}
	}
	for _, reference := range []string{"", " \t"} {
		_, do := send("", reference)
		requireNotSent(t, ErrInvalidRequest, "registryId or registryReference is required", do)
	}
	for _, p := range [][2]string{{testRegistryID, ""}, {"", " r "}, {testRegistryID, "r"}, {testRegistryID, " "}} {
		in, do := send(p[0], p[1])
		requireSentAs(t, in, do)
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
			requireNotSent(t, ErrInvalidWebhook, field+": it contains whitespace", send(func(w *WebhookRequest) { set(w, v) }))
		}
		for _, host := range []string{"mark..example", "ma!rk.example", "300.1.1.1", strings.Repeat("a", 64) + ".example"} {
			requireNotSent(t, ErrInvalidWebhook, field+": the host is not valid", send(func(w *WebhookRequest) { set(w, "https://"+host+"/MARK") }))
		}
		for _, port := range []string{"0", "00", "65536", "99999", "4294967739", "99999999999999999999"} {
			requireNotSent(t, ErrInvalidWebhook, field+": the port is not between 1 and 65535",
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
