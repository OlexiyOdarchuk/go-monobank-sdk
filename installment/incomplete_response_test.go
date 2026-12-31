package installment_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// responseCall is one method with a documented response body. call
// returns the method's result, so a test can check that nothing comes
// back with an error.
type responseCall struct {
	name   string
	status int
	call   func(*installment.Client) (any, error)
}

func callsWithResponseBody() []responseCall {
	ctx := context.Background()
	letter := &installment.OrderDataRequest{OrderID: "o"}
	const ok, created = http.StatusOK, http.StatusCreated

	return []responseCall{
		{"CreateOrder", created, func(c *installment.Client) (any, error) {
			return c.CreateOrder(ctx, minimumsOrder())
		}},
		{"CreateQRCartWithResponse", created, func(c *installment.Client) (any, error) {
			return c.CreateQRCartWithResponse(ctx, validCart())
		}},
		{"OrderState", ok, func(c *installment.Client) (any, error) { return c.OrderState(ctx, "o") }},
		{"ConfirmOrder", ok, func(c *installment.Client) (any, error) { return c.ConfirmOrder(ctx, "o") }},
		{"RejectOrder", ok, func(c *installment.Client) (any, error) { return c.RejectOrder(ctx, "o") }},
		{"ReturnOrder", ok, func(c *installment.Client) (any, error) {
			return c.ReturnOrder(ctx, &installment.ReturnRequest{OrderID: "o", StoreReturnID: "RET-1", Sum: installment.NewMoney(1, 0)})
		}},
		{"OrderInfo", ok, func(c *installment.Client) (any, error) { return c.OrderInfo(ctx, "o") }},
		{"OrderData", ok, func(c *installment.Client) (any, error) { return c.OrderData(ctx, "o") }},
		{"CheckPaid", ok, func(c *installment.Client) (any, error) { return c.CheckPaid(ctx, "o") }},
		{"GuaranteeLetterData", ok, func(c *installment.Client) (any, error) { return c.GuaranteeLetterData(ctx, letter) }},
		{"GuaranteeLetterDataV2", ok, func(c *installment.Client) (any, error) { return c.GuaranteeLetterDataV2(ctx, letter) }},
		{"ValidateClientLegacy", ok, func(c *installment.Client) (any, error) {
			return c.ValidateClientLegacy(ctx, "+380501234561")
		}},
		{"ValidateClient", ok, func(c *installment.Client) (any, error) {
			found, err := c.ValidateClient(ctx, "+380501234561")
			if !found {
				return nil, err
			}

			return found, err
		}},
		{"DailyReport", ok, func(c *installment.Client) (any, error) { return c.DailyReport(ctx, "2026-05-13") }},
	}
}

func clientReturning(t *testing.T, status int, body string) *installment.Client {
	t.Helper()
	cli, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})

	return cli
}

func TestEmptyResponseIsAnError(t *testing.T) {
	bodies := map[string]string{"empty": "", "whitespace": " \r\n", "null": "null"}
	for _, c := range callsWithResponseBody() {
		for name, body := range bodies {
			t.Run(c.name+"/"+name, func(t *testing.T) {
				got, err := c.call(clientReturning(t, c.status, body))
				require.ErrorIs(t, err, installment.ErrIncompleteResponse)
				assert.Empty(t, got)
			})
		}
		// Without Content-Length the client learns that the body is
		// empty only by reading it.
		t.Run(c.name+"/empty chunked", func(t *testing.T) {
			cli, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				assert.NoError(t, http.NewResponseController(w).Flush())
			})
			_, err := c.call(cli)
			require.ErrorIs(t, err, installment.ErrIncompleteResponse)
		})
	}
}

func TestGuaranteeLetterPDF_emptyBodyIsAnError(t *testing.T) {
	cli := clientReturning(t, http.StatusOK, "")
	pdf, err := cli.GuaranteeLetterPDF(context.Background(), &installment.OrderDataRequest{OrderID: "o"})
	require.ErrorIs(t, err, installment.ErrIncompleteResponse)
	assert.Nil(t, pdf)
}

// signedDataOID is 1.2.840.113549.1.7.2 in DER, the content type of CMS
// SignedData.
const signedDataOID = "\x06\x09\x2a\x86\x48\x86\xf7\x0d\x01\x07\x02"

func TestGuaranteeLetterPDF_notALetterIsAnError(t *testing.T) {
	cases := map[string]struct{ contentType, body string }{
		"gateway page":            {"text/html; charset=utf-8", "<!DOCTYPE html><title>Sign in</title>"},
		"page labelled as PDF":    {"application/pdf", "<html>Bad gateway</html>"},
		"JSON":                    {"application/json", `{"message":"ok"}`},
		"shorter than the marker": {"application/pdf", "%PD"},
		"marker not at the start": {"text/html", "<pre>%PDF-1.4</pre>"},
		"SEQUENCE without an OID": {"application/pdf", "\x30\x83\x01\x02\x03 something else"},
		"CMS data, not signed": {
			"application/pdf", "\x30\x83\x01\x02\x03\x06\x09\x2a\x86\x48\x86\xf7\x0d\x01\x07\x01\xa0",
		},
		"OID without a SEQUENCE": {"application/pdf", "\x31\x83\x01\x02\x03" + signedDataOID},
		"OID cut short":          {"application/pdf", "\x30\x83\x01\x02\x03" + signedDataOID[:10]},
		"OID past 20 bytes":      {"application/pdf", "\x30\x88\x01\x02\x03\x04\x05\x06\x07\x08" + signedDataOID},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cli, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", c.contentType)
				_, _ = w.Write([]byte(c.body))
			})
			pdf, err := cli.GuaranteeLetterPDF(context.Background(), &installment.OrderDataRequest{OrderID: "o"})
			require.ErrorIs(t, err, installment.ErrIncompleteResponse)
			assert.Nil(t, pdf)
			assert.NotContains(t, err.Error(), c.body)
		})
	}
}

// Only the body decides: a PDF is returned whatever it is labelled as.
func TestGuaranteeLetterPDF_contentTypeIsNotChecked(t *testing.T) {
	const body = "%PDF-1.7\n\x00\xff binary\n%%EOF\n"
	for _, contentType := range []string{"application/pdf", "application/octet-stream", "text/plain"} {
		t.Run(contentType, func(t *testing.T) {
			cli, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", contentType)
				_, _ = w.Write([]byte(body))
			})
			pdf, err := cli.GuaranteeLetterPDF(context.Background(), &installment.OrderDataRequest{OrderID: "o"})
			require.NoError(t, err)
			assert.Equal(t, []byte(body), pdf)
		})
	}
}

// The bank can answer with the PDF inside a CMS SignedData envelope.
// Only the beginning of the envelope is checked, so the bodies are
// synthetic: a SEQUENCE header, the OID and a few bytes.
func TestGuaranteeLetterPDF_signedPDFIsReturnedAsIs(t *testing.T) {
	const rest = "\xa0\x80%PDF-1.7\x00\xff"
	bodies := map[string]string{
		"3-byte length":        "\x30\x83\x01\x02\x03" + signedDataOID + rest,
		"2-byte length":        "\x30\x82\x01\x02" + signedDataOID + rest,
		"OID ends at 20 bytes": "\x30\x87\x01\x02\x03\x04\x05\x06\x07" + signedDataOID + rest,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			cli := clientReturning(t, http.StatusOK, body)
			letter, err := cli.GuaranteeLetterPDF(context.Background(), &installment.OrderDataRequest{OrderID: "o"})
			require.NoError(t, err)
			assert.Equal(t, []byte(body), letter)
		})
	}
}

func TestResponseWithoutRequiredFieldIsAnError(t *testing.T) {
	recordsWithoutFields := []string{
		`{}`, `{"store_order_id":""}`, `{"store_order_id":null,"total_sum":null,"reverse_list":null}`,
		`{"order_id":"BODY-MARK"}`, `{"message":"BODY-MARK","state":"SUCCESS"}`,
		`{"store_order_id":" "}`, `{"store_order_id":"\t\r\n","iban":" ","source":"  ","total_sum":0}`,
	}
	required := map[string][]string{
		"CreateOrder":              {`{}`, `{"order_id":""}`, `{"order_id":null}`, `{"id":"o"}`, `{"order_id":" "}`},
		"CreateQRCartWithResponse": {`{}`, `{"id":""}`, `{"id":null}`, `{"order_id":"o"}`, `{"id":"\t "}`},
		"OrderState":               {`{}`, `{"state":"SUCCESS"}`, `{"order_id":"","state":"SUCCESS"}`, `{"order_id":"o"}`, `{"order_id":"o","state":""}`, `{"order_sub_state":"DONE"}`, `{"state":"\t"}`},
		"ConfirmOrder":             {`{}`, `{"state":"SUCCESS"}`, `{"order_id":" ","state":"SUCCESS"}`, `{"order_id":"o"}`, `{"order_id":"o","state":null}`, `{"state":" "}`},
		"RejectOrder":              {`{}`, `{"state":"FAIL"}`, `{"order_id":null,"state":"FAIL"}`, `{"order_id":"o"}`, `{"message":"ok"}`, "{\"state\":\"\u00a0\"}"},
		"ReturnOrder":              {`{}`, `{"status":""}`, `{"status":null}`, `{"status":" "}`, `{"message":"BODY-MARK"}`},
		"CheckPaid":                {`{}`, `{"fully_paid":null}`, `{"bank_can_return_money_to_card":true}`},
		"ValidateClient":           {`{}`, `{"found":null}`, `{"message":"ok"}`},
		"ValidateClientLegacy":     {`{}`, `{"found":null}`, `{"client":{"first_name":"BODY-MARK"}}`},
		"OrderInfo":                recordsWithoutFields,
		"OrderData":                recordsWithoutFields,
		"DailyReport": {
			`{}`, `{"orders":null}`, `{"message":"BODY-MARK"}`, `{"orders":[{}]}`, `{"orders":[null]}`,
			`{"orders":[{"order_id":""}]}`, `{"orders":[{"order_id":null}]}`,
			`{"orders":[{"invoice_number":"BODY-MARK","total_sum":100.5}]}`,
			`{"orders":[{"order_id":"o"},{"odb_contract_number":"BODY-MARK"}]}`,
			`{"orders":[{"order_id":" "}]}`, `{"orders":[{"order_id":"o"},{"order_id":"\t","invoice_number":"BODY-MARK"}]}`,
		},
	}
	for _, c := range callsWithResponseBody() {
		for _, body := range required[c.name] {
			t.Run(c.name+"/"+body, func(t *testing.T) {
				got, err := c.call(clientReturning(t, c.status, body))
				require.ErrorIs(t, err, installment.ErrIncompleteResponse)
				if c.name == "DailyReport" { // a list without the rows that cannot be read
					assert.Empty(t, got)
				} else {
					assert.Nil(t, got)
				}
				assert.NotContains(t, err.Error(), "BODY-MARK")
			})
		}
	}
}

func TestRecordOfAnotherTypeIsAnError(t *testing.T) {
	bodies := map[string][]string{
		"OrderInfo": {`{"total_sum":["BODY-MARK"]}`, `["BODY-MARK"]`},
		"OrderData": {`{"total_sum":["BODY-MARK"]}`, `["BODY-MARK"]`},
		"DailyReport": {
			`{"orders":"BODY-MARK"}`, `{"orders":{}}`, `{"orders":987654321}`,
			`[]`,
		},
	}
	for _, c := range callsWithResponseBody() {
		for _, body := range bodies[c.name] {
			t.Run(c.name+"/"+body, func(t *testing.T) {
				got, err := c.call(clientReturning(t, c.status, body))
				require.ErrorIs(t, err, installment.ErrIncompleteResponse)
				require.ErrorContains(t, err, "decode response")
				assert.Empty(t, got)
				assert.NotContains(t, err.Error(), "BODY-MARK")
				assert.NotContains(t, err.Error(), "987654321")
			})
		}
	}
}

// The text says what is missing, and for a report in which operation,
// counting from 1.
func TestRecordErrorText(t *testing.T) {
	ctx := context.Background()
	_, err := clientReturning(t, http.StatusOK, `{}`).OrderInfo(ctx, "o")
	require.EqualError(t, err, "installment: incomplete response: no order fields")
	_, err = clientReturning(t, http.StatusOK, `{}`).OrderData(ctx, "o")
	require.EqualError(t, err, "installment: incomplete response: no order fields")
	_, err = clientReturning(t, http.StatusOK, `{}`).DailyReport(ctx, "2026-05-13")
	require.EqualError(t, err, "installment: incomplete response: no orders")
	_, err = clientReturning(t, http.StatusOK, `{"orders":[{"order_id":"o","total_sum":1,"transferred_sum":1,"commission":1},{}]}`).DailyReport(ctx, "2026-05-13")
	require.EqualError(t, err, "installment: incomplete response: operation 2: no order_id")
}

// The spec's OrderShortInfo has no required field, and its source has two
// channels that a create request cannot send, so an order need not have a
// store_order_id. Whatever the bank did send reaches the caller.
func TestOrderDetailsWithAnyFieldAreAccepted(t *testing.T) {
	ctx := context.Background()
	for body, want := range map[string]installment.OrderShortInfo{
		`{"total_sum":2499.99,"source":"MARKETPLACE","create_timestamp":"2024-01-16T16:49:51","reverse_list":[]}`: {
			TotalSum: installment.NewMoney(2499, 99), Source: installment.SourceMarketplace,
			CreateTimestamp: "2024-01-16T16:49:51", ReverseList: []installment.Reverse{},
		},
		// An optional blank field must survive when another field identifies the response.
		`{"store_order_id":" ","total_sum":0.01}`: {StoreOrderID: " ", TotalSum: installment.NewMoney(0, 1)},

		`{"total_sum":0.01}`:                {TotalSum: installment.NewMoney(0, 1)},
		`{"source":"CHECKOUT"}`:             {Source: installment.SourceCheckout},
		`{"invoice_number":"INV-001234"}`:   {InvoiceNumber: "INV-001234"},
		`{"invoice_date":"2024-01-23"}`:     {InvoiceDate: "2024-01-23"},
		`{"point_id":"STORE-001"}`:          {PointID: "STORE-001"},
		`{"store_order_id":"s"}`:            {StoreOrderID: "s"},
		`{"create_timestamp":"2024-01-16"}`: {CreateTimestamp: "2024-01-16"},
		`{"reverse_list":[{"sum":500}]}`:    {ReverseList: []installment.Reverse{{Sum: installment.NewMoney(500, 0)}}},
		`{"maskedCard":"5375 41** **** 1"}`: {MaskedCard: "5375 41** **** 1"},
		`{"iban":"UA12"}`:                   {IBAN: "UA12"},
		`{"store_order_id":" s "}`:          {StoreOrderID: " s "},
	} {
		t.Run(body, func(t *testing.T) {
			got, err := clientReturning(t, http.StatusOK, body).OrderData(ctx, "o")
			require.NoError(t, err)
			assert.Equal(t, want, *got)
			got, err = clientReturning(t, http.StatusOK, body).OrderInfo(ctx, "o")
			require.NoError(t, err)
			assert.Equal(t, want, *got)
		})
	}
}

// Whitespace is trimmed only to decide: the value reaches the caller as
// the bank sent it.
func TestResponseValuesKeepTheirSpaces(t *testing.T) {
	ctx := context.Background()
	order, err := clientReturning(t, http.StatusCreated, `{"order_id":" o "}`).
		CreateOrder(ctx, minimumsOrder())
	require.NoError(t, err)
	assert.Equal(t, " o ", order.OrderID)
	cart, err := clientReturning(t, http.StatusCreated, `{"id":" o "}`).
		CreateQRCartWithResponse(ctx, validCart())
	require.NoError(t, err)
	assert.Equal(t, " o ", cart.ID)
	state, err := clientReturning(t, http.StatusOK, `{"order_id":" o ","state":" SUCCESS "}`).OrderState(ctx, " o ")
	require.NoError(t, err)
	assert.Equal(t, installment.OrderState(" SUCCESS "), state.State)
	orders, err := clientReturning(t, http.StatusOK, `{"orders":[{"order_id":" o ","total_sum":1,"transferred_sum":1,"commission":1}]}`).DailyReport(ctx, "2026-05-13")
	require.NoError(t, err)
	require.Len(t, orders, 1)
	assert.Equal(t, " o ", orders[0].OrderID)
}

// An empty list is the report of a day without operations.
func TestDailyReport_dayWithoutOperations(t *testing.T) {
	orders, err := clientReturning(t, http.StatusOK, `{"orders":[]}`).DailyReport(context.Background(), "2026-05-13")
	require.NoError(t, err)
	assert.NotNil(t, orders)
	assert.Empty(t, orders)
}

func TestResponseFlagOfAnotherTypeIsAnError(t *testing.T) {
	flags := map[string]string{
		"CheckPaid": "fully_paid", "ValidateClient": "found", "ValidateClientLegacy": "found",
	}
	for _, c := range callsWithResponseBody() {
		flag, ok := flags[c.name]
		if !ok {
			continue
		}
		for _, value := range []string{`"BODY-MARK"`, `"true"`, `987654321`, `{}`} {
			t.Run(c.name+"/"+value, func(t *testing.T) {
				got, err := c.call(clientReturning(t, c.status, `{"`+flag+`":`+value+`}`))
				require.ErrorIs(t, err, installment.ErrIncompleteResponse)
				assert.Nil(t, got)
				assert.NotContains(t, err.Error(), "BODY-MARK")
				assert.NotContains(t, err.Error(), "987654321")
			})
		}
	}
}

// A flag that is false is an answer, not a missing one, and every field
// that was sent reaches the caller.
func TestFlagsOfTheResponseAreKept(t *testing.T) {
	ctx := context.Background()
	for _, want := range []installment.CheckInstallmentsResponse{
		{}, {FullyPaid: true}, {BankCanReturnMoneyToCard: true}, {FullyPaid: true, BankCanReturnMoneyToCard: true},
	} {
		body, err := json.Marshal(want)
		require.NoError(t, err)
		got, err := clientReturning(t, http.StatusOK, string(body)).CheckPaid(ctx, "o")
		require.NoError(t, err)
		assert.Equal(t, want, *got)
	}
	// Without bank_can_return_money_to_card the main answer still counts.
	paid, err := clientReturning(t, http.StatusOK, `{"fully_paid":true}`).CheckPaid(ctx, "o")
	require.NoError(t, err)
	assert.Equal(t, installment.CheckInstallmentsResponse{FullyPaid: true}, *paid)

	for body, want := range map[string]bool{`{"found":true}`: true, `{"found":false}`: false} {
		found, err := clientReturning(t, http.StatusOK, body).ValidateClient(ctx, "+380501234561")
		require.NoError(t, err)
		assert.Equal(t, want, found)

		legacy, err := clientReturning(t, http.StatusOK, body).ValidateClientLegacy(ctx, "+380501234561")
		require.NoError(t, err)
		assert.Equal(t, installment.ValidateClientResponse{Found: want}, *legacy)
	}
}

// The spec marks no response field as required, the ones the SDK already
// checks included, so its silence decides nothing: checked are the fields the
// order flow cannot go on without, the flag a yes-or-no call is made for, and
// the id and the sums of each operation of a report. Of an order's details and
// of the letter, any one field is enough.
func TestResponseWithoutOptionalFieldsIsAccepted(t *testing.T) {
	accepted := map[string]string{
		"CreateOrder":              `{"order_id":"o"}`,
		"CreateQRCartWithResponse": `{"id":"o"}`,
		"OrderState":               `{"order_id":"o","state":"SOME_FUTURE_STATE"}`,
		"ConfirmOrder":             `{"order_id":"o","state":"SUCCESS"}`,
		"RejectOrder":              `{"order_id":"o","state":"FAIL"}`,
		"ReturnOrder":              `{"status":"OK"}`,
		"OrderInfo":                `{"total_sum":2500}`,
		"OrderData":                `{"total_sum":2500}`,
		"CheckPaid":                `{"fully_paid":false}`,
		"GuaranteeLetterData":      `{"header":{"request_id":"r"}}`,
		"GuaranteeLetterDataV2":    `{"header":{"request_id":"r"}}`,
		"ValidateClientLegacy":     `{"found":false}`,
		"ValidateClient":           `{"found":false}`,
		"DailyReport":              `{"orders":[{"order_id":"o","total_sum":1,"transferred_sum":1,"commission":1}]}`,
	}
	for _, c := range callsWithResponseBody() {
		body, ok := accepted[c.name]
		require.Truef(t, ok, "no case for %s", c.name)
		t.Run(c.name, func(t *testing.T) {
			_, err := c.call(clientReturning(t, c.status, body))
			require.NoError(t, err)
		})
	}
}
