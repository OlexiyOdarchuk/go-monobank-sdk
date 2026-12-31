package business

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The account and the tax number of the spec's examples.
const (
	testSenderIBAN   = "UA293220010000026000000000001"
	testReceiverIBAN = "UA213223130000026007233566001"
	testINN          = "3096889974"
)

// valueCall is a call with one value of the caller's in it. field is how its
// error names the value.
type valueCall struct {
	name, field string
	do          func(t *testing.T, c *Client, v string) error
}

func paymentWith(field string, set func(*PaymentRequest, string)) valueCall {
	return valueCall{"PreparePayment", field, func(t *testing.T, c *Client, v string) error {
		in := validPayment()
		set(&in, v)
		_, err := c.PreparePayment(t.Context(), "key-1", &in)

		return err
	}}
}

func contactWith(field string, set func(*CreateContactRequest, string)) valueCall {
	return valueCall{"CreateContact", field, func(t *testing.T, c *Client, v string) error {
		in := CreateContactRequest{INN: testINN}
		set(&in, v)

		return c.CreateContact(t.Context(), &in)
	}}
}

func registryWith(field string, set func(*CreateSalaryRegistryRequest, string)) valueCall {
	return valueCall{"CreateSalaryRegistry", field, func(t *testing.T, c *Client, v string) error {
		in := validRegistry()
		set(&in, v)
		_, err := c.CreateSalaryRegistry(t.Context(), testSalaryKey, &in)

		return err
	}}
}

func batchWith(field string, set func(*SubmitSalaryRegistryBatchRequest, string)) valueCall {
	return valueCall{"SubmitSalaryRegistryBatch", field, func(t *testing.T, c *Client, v string) error {
		in := validBatch()
		set(&in, v)
		_, err := c.SubmitSalaryRegistryBatch(t.Context(), testSalaryKey, &in)

		return err
	}}
}

// rowWith sets a field of the second recipient, in both registry calls.
func rowWith(field string, set func(*SalaryRecipient, string)) []valueCall {
	row := func(v string) SalaryRecipient {
		r := validRecipient()
		set(&r, v)

		return r
	}
	field = "recipient 2: " + field

	return []valueCall{
		registryWith(field, func(in *CreateSalaryRegistryRequest, v string) { in.Recipients = append(in.Recipients, row(v)) }),
		batchWith(field, func(in *SubmitSalaryRegistryBatchRequest, v string) { in.Recipients = append(in.Recipients, row(v)) }),
	}
}

func payslipWith(field string, set func(*BatchEmployee, string)) valueCall {
	return valueCall{"UploadPayslips", field, func(t *testing.T, c *Client, v string) error {
		e := BatchEmployee{Identification: testINN, Attributes: BatchAttributes{{AttributeName: "Премія", Value: "1"}}}
		set(&e, v)
		_, err := c.UploadPayslips(t.Context(), &BatchPayslipRequest{Period: "2026-01", Employees: BatchEmployees{e}})

		return err
	}}
}

// checkValues runs each call with each value, without a server: there are
// hundreds. A value that is taken is only known to be sent: the answer does not
// matter.
func checkValues(t *testing.T, calls []valueCall, taken, refused []string, rule string) {
	t.Helper()
	sent := 0
	c := New("tok", monobank.WithRetry(1, 1, 1), monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
		sent++

		return nil, errors.New("no answer")
	})))
	for _, call := range calls {
		for _, v := range taken {
			sent = 0
			err := call.do(t, c, v)
			require.NotErrorIs(t, err, ErrInvalidRequest, "%s %s: %q", call.name, call.field, v)
			assert.Equal(t, 1, sent, "%s %s: %q", call.name, call.field, v)
		}
		for _, v := range refused {
			sent = 0
			err := call.do(t, c, v)
			require.ErrorIs(t, err, ErrInvalidRequest, "%s %s: %q", call.name, call.field, v)
			assert.Contains(t, err.Error(), ": "+call.field+" "+rule, "%s: %q", call.name, v)
			assert.NotContains(t, err.Error(), v, "the error does not repeat a value")
			assert.Zero(t, sent, "%s %s: %q is not sent", call.name, call.field, v)
		}
	}
}

// ISO 13616: a country, two check digits and up to 30 letters or digits. A
// Ukrainian IBAN has 29 characters, as every example of the spec. The check
// digits are the bank's to verify: those of the spec's own webhook example
// (UA00…) are wrong.
func TestRequestValues_iban(t *testing.T) {
	from, to := time.Unix(1, 0), time.Unix(2, 0)
	calls := append([]valueCall{
		paymentWith("senderIban", func(p *PaymentRequest, v string) { p.SenderIBAN = v }),
		paymentWith("receiver.iban", func(p *PaymentRequest, v string) { p.Receiver.IBAN = v }),
		contactWith("iban", func(c *CreateContactRequest, v string) { c.IBAN = v }),
		registryWith("senderIban", func(r *CreateSalaryRegistryRequest, v string) { r.SenderIBAN = v }),
		batchWith("senderIban", func(r *SubmitSalaryRegistryBatchRequest, v string) { r.SenderIBAN = v }),
		{"Account", "iban", func(t *testing.T, c *Client, v string) error {
			_, err := c.Account(t.Context(), v)

			return err
		}},
		{"AccountBalances", "iban", func(t *testing.T, c *Client, v string) error {
			_, err := c.AccountBalances(t.Context(), v, "2026-01-01", "2026-01-31")

			return err
		}},
		{"Statement", "account", func(t *testing.T, c *Client, v string) error {
			_, err := c.Statement(t.Context(), v, from, to, "", 0)

			return err
		}},
		{"StatementAll", "account", func(t *testing.T, c *Client, v string) error {
			for _, err := range c.StatementAll(t.Context(), v, from, to, 0) {
				return err
			}

			return nil
		}},
	}, rowWith("iban", func(r *SalaryRecipient, v string) { r.IBAN = v })...)

	checkValues(t, calls, []string{
		testSenderIBAN, testReceiverIBAN, "UA000000000000000000000000000",
		"GB82WEST12345698765432", "NO9386011117947", "MT84MALT011000012345MTLCAST001S",
		"XX00" + strings.Repeat("a", 30), "XX000",
	}, []string{
		"21133352", "UA21", "XX00", testReceiverIBAN[:28], testReceiverIBAN + "1", strings.ToLower(testReceiverIBAN),
		"UA21 3223 1300 0002 6007 2335 6600 1", " " + testReceiverIBAN, testReceiverIBAN + "\n", testReceiverIBAN[:28] + "\x00",
		"XX00" + strings.Repeat("a", 31), "1A213223130000026007233566001", "U1213223130000026007233566001",
		"UAA13223130000026007233566001", "UA2A3223130000026007233566001", "UА213223130000026007233566001", // the second letter is Cyrillic
		"UA21322313000002600723356600-", "UA2132231300000260072335660٠",
	}, "must be an IBAN")

	for _, call := range calls {
		err := call.do(t, New("tok"), " ")
		require.ErrorIs(t, err, ErrInvalidRequest)
		assert.Contains(t, err.Error(), ": "+call.field+" is empty or blank", call.name)
	}
	// The spec requires no field of a contact.
	bodies, err := sentBody(t, func(c *Client) error { return c.CreateContact(t.Context(), &CreateContactRequest{INN: testINN}) })
	require.NoError(t, err)
	assert.Equal(t, []string{`{"inn":"` + testINN + `"}`}, bodies)
}

// "РНОКПП (ІПН) одержувача, 10 цифр" (SearchSalaryRegistryRecipientRequest);
// the other calls name the same field "ІПН (РНОКПП)".
func TestRequestValues_inn(t *testing.T) {
	calls := append([]valueCall{
		contactWith("inn", func(c *CreateContactRequest, v string) { c.INN = v }),
		{"SearchSalaryRegistryRecipients", "inn", func(t *testing.T, c *Client, v string) error {
			_, err := c.SearchSalaryRegistryRecipients(t.Context(), &SearchSalaryRegistryRecipientRequest{RegistryReference: "r", INN: v})

			return err
		}},
	}, rowWith("inn", func(r *SalaryRecipient, v string) { r.INN = v })...)
	checkValues(t, calls, []string{testINN, "0000000001"}, []string{
		"309688997", "30968899741", "309688997X", " " + testINN, testINN + " ", "٣٠٩٦٨", "３０９６８８９９７４",
	}, "must be 10 digits")
}

// A person may have no tax number: the error says what to give instead, but in
// the search, where the recipient is looked up as it was uploaded.
func TestRequestValues_innErrorNamesTheDocument(t *testing.T) {
	const hint = "documentType and documentNumber"
	calls := append(rowWith("inn", func(r *SalaryRecipient, v string) { r.INN = v }),
		contactWith("inn", func(c *CreateContactRequest, v string) { c.INN = v }))
	for _, call := range calls {
		err := call.do(t, New("tok"), "АБ123456")
		require.ErrorIs(t, err, ErrInvalidRequest)
		assert.Contains(t, err.Error(), hint, call.name)
	}
	_, err := New("tok").SearchSalaryRegistryRecipients(t.Context(), &SearchSalaryRegistryRecipientRequest{RegistryReference: "r", INN: "1"})
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.NotContains(t, err.Error(), hint)
}

// The spec gives the receiver's code and name no form, so only the two
// swapped are refused. A passport number may be all letters (ICAO Doc 9303),
// and «365» and «1+1» are real names.
func TestPreparePayment_codeAndNameSwapped(t *testing.T) {
	send := func(code, name string) func(c *Client) error {
		return func(c *Client) error {
			in := validPayment()
			in.Receiver.EDRPOU, in.Receiver.Name = code, name
			_, err := c.PreparePayment(t.Context(), "key-1", &in)

			return err
		}
	}
	for _, p := range [][2]string{
		{"21133352", `ТОВ "Приклад"`}, {testINN, "Петренко Петро"}, {"123456789", "24 Години"}, {"АБ123456", "Li"},
		{"21133352", "365"}, {"21133352", "1+1"}, {"21133352", "1234567"}, {"21133352", "12345678901"},
		{"21133352", "2113 3352"}, {"21133352", "２１１３３３５２"}, {"CFGHJKLMN", "Schmidt Anna"}, {" 21133352 ", "X"},
	} {
		bodies, err := sentBody(t, send(p[0], p[1]))
		require.NoError(t, err, "%q", p)
		assert.Len(t, bodies, 1)
	}
	for _, p := range [][2]string{
		{`ТОВ "MARK"`, "21133352"}, {"Петренко MARK", testINN}, {"ТОВ MARK", "ТОВ MARK"}, {"MARK MARK", "Li Na"},
	} {
		requireNotSent(t, ErrInvalidRequest, "receiver.edrpou has no digit", send(p[0], p[1]))
	}
	for _, name := range []string{"21133352", "123456789", testINN, " " + testINN + " "} {
		requireNotSent(t, ErrInvalidRequest, "receiver.name is only a number of 8 to 10 digits", send("CFGHJKLMN", name))
	}
}

// No name, code or id has a control character.
func TestRequestValues_controlCharacters(t *testing.T) {
	document := func(set func(docType *DocumentType, number, series *string, v string)) func(*SalaryRecipient, string) {
		return func(r *SalaryRecipient, v string) {
			r.INN, r.DocumentType, r.DocumentNumber = "", IDCard, "123456"
			set(&r.DocumentType, &r.DocumentNumber, &r.DocumentSeries, v)
		}
	}
	calls := []valueCall{
		paymentWith("receiver.edrpou", func(p *PaymentRequest, v string) { p.Receiver.EDRPOU = v }),
		paymentWith("receiver.name", func(p *PaymentRequest, v string) { p.Receiver.Name = v }),
		paymentWith("externalReference", func(p *PaymentRequest, v string) { p.ExternalReference = v }),
		paymentWith("ultimateDebit.id", func(p *PaymentRequest, v string) { p.UltimateDebit = &UltimateDebit{ID: v, Name: "Петро"} }),
		paymentWith("ultimateDebit.name", func(p *PaymentRequest, v string) { p.UltimateDebit = &UltimateDebit{ID: "1", Name: v} }),
		contactWith("firstName", func(c *CreateContactRequest, v string) { c.FirstName = v }),
		contactWith("lastName", func(c *CreateContactRequest, v string) { c.LastName = v }),
		contactWith("middleName", func(c *CreateContactRequest, v string) { c.MiddleName = v }),
		contactWith("pan", func(c *CreateContactRequest, v string) { c.PAN = v }),
		contactWith("documentNumber", func(c *CreateContactRequest, v string) { c.DocumentNumber = v }),
		registryWith("registryName", func(r *CreateSalaryRegistryRequest, v string) { r.RegistryName = v }),
		registryWith("salaryRegistryType", func(r *CreateSalaryRegistryRequest, v string) { r.SalaryRegistryType = v }),
		batchWith("registryReference", func(r *SubmitSalaryRegistryBatchRequest, v string) { r.RegistryReference = v }),
		batchWith("registryName", func(r *SubmitSalaryRegistryBatchRequest, v string) { r.RegistryName = v }),
		batchWith("salaryRegistryType", func(r *SubmitSalaryRegistryBatchRequest, v string) { r.SalaryRegistryType = v }),
		payslipWith("employee 1: identification", func(e *BatchEmployee, v string) { e.Identification = v }),
	}
	for field, set := range map[string]func(*SalaryRecipient, string){
		"fullName":          func(r *SalaryRecipient, v string) { r.FullName = v },
		"additionalPurpose": func(r *SalaryRecipient, v string) { r.AdditionalPurpose = v },
		"documentType":      document(func(d *DocumentType, _, _ *string, v string) { *d = DocumentType(v) }),
		"documentNumber":    document(func(_ *DocumentType, n, _ *string, v string) { *n = v }),
		"documentSeries":    document(func(_ *DocumentType, _, s *string, v string) { *s = v }),
	} {
		calls = append(calls, rowWith(field, set)...)
	}
	checkValues(t, calls, []string{"О'Ніл-Ґалаґан №1"}, []string{"a\x001", "a\t1", "a\n1", "a\r1", "a\x1b1", "a\x7f1", "a\u00851"},
		"must not have control characters")
	checkValues(t, []valueCall{paymentWith("payCode", func(p *PaymentRequest, v string) { p.PayCode = v })},
		[]string{"058"}, []string{"0\x008", "0\t8"}, "must not have control characters")
}

// The spec limits the purpose of a payment only in length, and calls the
// attributes of a payslip "довільні": lines and tabs are their text too.
func TestRequestValues_textWithLines(t *testing.T) {
	checkValues(t, []valueCall{
		paymentWith("destination", func(p *PaymentRequest, v string) { p.Destination = v }),
		payslipWith("employee 1, attribute 1: attributeName", func(e *BatchEmployee, v string) { e.Attributes[0].AttributeName = v }),
		payslipWith("employee 1, attribute 1: value", func(e *BatchEmployee, v string) { e.Attributes[0].Value = v }),
		payslipWith("employee 1, attribute 1: attributeSuffix", func(e *BatchEmployee, v string) { e.Attributes[0].AttributeSuffix = v }),
	}, []string{"Рахунок 42\nбез ПДВ", "Рахунок 42\r\nбез ПДВ", "Рахунок\t42"},
		[]string{"Рахунок\x0042", "Рахунок\x1b42", "Рахунок\x7f42", "Рахунок\v42", "Рахунок\u008542"},
		"must not have control characters")
}

// The pattern of additionalInfo is .{6,130}, and "." matches every character
// but a line terminator, so a tab is allowed.
func TestPreparePayment_additionalInfoByItsPattern(t *testing.T) {
	calls := []valueCall{paymentWith("additionalInfo", func(p *PaymentRequest, v string) { p.AdditionalInfo = v })}
	checkValues(t, calls, []string{"101;\tподаток", "101;\u0085податок"}, []string{"101;\nподаток", "101;\u2028податок"},
		"must not have a line break")
}

// What an earlier version of the SDK let through is still found and
// finalized by the same value.
func TestRequestValues_lookupsAreLeftToTheBank(t *testing.T) {
	const reference = "ref\t1"
	for name, do := range map[string]func(c *Client) error{
		"PaymentStateByReference": func(c *Client) error {
			_, err := c.PaymentStateByReference(t.Context(), reference)

			return err
		},
		"FinalizeSalaryRegistry": func(c *Client) error { return c.FinalizeSalaryRegistry(t.Context(), reference) },
		"SearchSalaryRegistryRecipients": func(c *Client) error {
			_, err := c.SearchSalaryRegistryRecipients(t.Context(), &SearchSalaryRegistryRecipientRequest{RegistryReference: reference, INN: testINN})

			return err
		},
		"DeletePayslips": func(c *Client) error {
			return c.DeletePayslips(t.Context(), &DeletePayslipsRequest{Period: "2026-01", Identifications: []string{reference}})
		},
	} {
		bodies, err := sentBody(t, do)
		require.NotErrorIs(t, err, ErrInvalidRequest, name)
		assert.Len(t, bodies, 1, name)
	}
}

// A missing list is not an empty one: "nobody" would be a wrong answer.
func TestAnswers_requiredLists(t *testing.T) {
	calls := map[string]struct {
		field string
		rest  string // the other members of the answer
		do    func(c *Client) (rows int, err error)
	}{
		"Contacts": {"contacts", `"hasMore":false`, func(c *Client) (int, error) {
			page, err := c.Contacts(t.Context(), 0, 0)
			if err != nil {
				return 0, err
			}

			return len(page.Contacts), nil
		}},
		"SearchContacts": {"contacts", `"hasMore":false`, func(c *Client) (int, error) {
			page, err := c.SearchContacts(t.Context(), "Петренко", 0, 0)
			if err != nil {
				return 0, err
			}

			return len(page.Contacts), nil
		}},
		"ContactsAll": {"contacts", `"hasMore":false`, func(c *Client) (rows int, err error) {
			for _, err := range c.ContactsAll(t.Context(), 0) {
				if err != nil {
					return rows, err
				}
				rows++
			}

			return rows, nil
		}},
		"SearchSalaryRegistryRecipients": {"recipients", `"registryState":"DONE"`, func(c *Client) (int, error) {
			out, err := c.SearchSalaryRegistryRecipients(t.Context(), &SearchSalaryRegistryRecipientRequest{RegistryReference: "r", INN: testINN})
			if err != nil {
				return 0, err
			}

			return len(out.Recipients), nil
		}},
	}
	for name, call := range calls {
		for _, body := range []string{`{` + call.rest + `}`, `{` + call.rest + `,"` + call.field + `":null}`} {
			_, err := call.do(clientAnswering(t, body))
			require.ErrorIs(t, err, noFieldError(call.field), "%s: %s", name, body)
		}
		for list, want := range map[string]int{`[]`: 0, `[{"id":"a"}]`: 1} {
			rows, err := call.do(clientAnswering(t, `{`+call.rest+`,"`+call.field+`":`+list+`}`))
			require.NoError(t, err, "%s: %s", name, list)
			assert.Equal(t, want, rows, "%s: %s", name, list)
		}
	}
}

// Two pages that take turns are never equal to the one before, and contacts
// without an id cannot be told apart by it.
func TestContactsWalk_pagesWithoutIDsThatTakeTurns(t *testing.T) {
	pages := []string{`[{"fullName":"a"},{"fullName":"b"}]`, `[{"fullName":"c"},{"fullName":" "}]`}
	for name := range contactWalks(t.Context(), nil, 0) {
		calls := 0
		c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"hasMore":true,"contacts":` + pages[calls%2] + `}`))
			calls++
		})
		rows := 0
		var last error
		for _, err := range contactWalks(t.Context(), c, 2)[name] {
			if last = err; err == nil {
				rows++
			}
			if calls > 20 {
				break
			}
		}
		require.ErrorContains(t, last, "10 pages in a row without a new contact", name)
		assert.Equal(t, 12, calls, "%s: 2 pages with new contacts and 10 without", name)
		assert.Equal(t, 24, rows, "%s: each contact without an id is given", name)
	}
}
