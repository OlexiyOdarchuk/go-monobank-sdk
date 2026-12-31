package installment_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// stateAnswer is an answer of state, confirm and reject with both fields the
// SDK requires.
const stateAnswer = `{"order_id":"o","state":"IN_PROCESS"}`

func TestWithHTTPClient_nilKeepsTheDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(stateAnswer))
	}))
	defer srv.Close()
	c, err := installment.New("store", "secret", installment.WithBaseURL(srv.URL), installment.WithHTTPClient(nil))
	require.NoError(t, err)
	_, err = c.OrderState(t.Context(), "o")
	require.NoError(t, err)
}

func TestNew_refusesAnInvalidBaseURL(t *testing.T) {
	for name, u := range map[string]string{
		"empty":             "",
		"no scheme":         "u2.example/MARK",
		"no scheme, slash":  "//u2.example",
		"no host":           "https:///MARK",
		"port without host": "https://:8443",
		"opaque":            "https:u2.example",
		"unparsable":        "https://u2.example/%zzMARK",
		"space in host":     "https://u2 example/MARK",
		"user":              "https://MARK@u2.example",
		"user, password":    "https://u:MARK@u2.example",
		"empty user":        "https://@u2.example",
		"query":             "https://u2.example?a=MARK",
		"empty query":       "https://u2.example/?",
		"fragment":          "https://u2.example/#MARK",
		"empty fragment":    "https://u2.example#",
		"other scheme":      "ftp://127.0.0.1/MARK",
		"port 0":            "https://u2.example:0/MARK",
		"port 65536":        "https://u2.example:65536/MARK",
		"huge port":         "https://u2.example:99999999999999999999/MARK",
	} {
		t.Run(name, func(t *testing.T) {
			c, err := installment.New("store", "secret", installment.WithBaseURL(u))
			require.ErrorIs(t, err, installment.ErrInvalidBaseURL)
			assert.Nil(t, c)
			assert.NotContains(t, err.Error(), "MARK")
		})
	}
	// Plain http stays the reason even when more is wrong, and the opt-out
	// allows only plain http.
	_, err := installment.New("store", "secret", installment.WithBaseURL("http://u@u2.example"))
	require.ErrorIs(t, err, installment.ErrInsecureBaseURL)
	_, err = installment.New("store", "secret", installment.WithBaseURL("http://u@u2.example"), installment.WithInsecureBaseURL(true))
	require.ErrorIs(t, err, installment.ErrInvalidBaseURL)
	_, err = installment.New("store", "secret", installment.WithBaseURL("ftp://u2.example"), installment.WithInsecureBaseURL(true))
	require.ErrorIs(t, err, installment.ErrInvalidBaseURL)
}

func TestNew_acceptsEveryPort(t *testing.T) {
	for _, u := range []string{"https://u2.example:1", "https://u2.example:65535", "https://[::1]:443/x"} {
		_, err := installment.New("store", "secret", installment.WithBaseURL(u))
		require.NoError(t, err, u)
	}
}

func TestNew_refusesABlankSecret(t *testing.T) {
	for _, secret := range []string{"", " ", "\t\r\n"} {
		_, err := installment.New("store", secret)
		require.ErrorIs(t, err, installment.ErrEmptySecret, "%q", secret)
	}
	_, err := installment.New("store", " s ")
	require.NoError(t, err)
}

func TestBaseURL_pathIsAPrefix(t *testing.T) {
	for base, want := range map[string]string{
		"":        "/api/order/state",
		"/":       "/api/order/state",
		"/bank":   "/bank/api/order/state",
		"/bank//": "/bank/api/order/state",
	} {
		t.Run(base, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.RequestURI
				_, _ = w.Write([]byte(stateAnswer))
			}))
			defer srv.Close()
			c, err := installment.New("store", "secret", installment.WithBaseURL(srv.URL+base))
			require.NoError(t, err)
			_, err = c.OrderState(t.Context(), "o")
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func TestNew_refusesAStoreIDThatCannotBeSent(t *testing.T) {
	for _, id := range []string{"", " ", "\t\r\n", "\u00a0"} {
		_, err := installment.New(id, "secret")
		require.ErrorIs(t, err, installment.ErrEmptyStoreID, "%q", id)
	}
	for _, id := range []string{"MARK\nx", "MARK\r", "MARK\x00", "MARK\x1f", "MARK\x7f"} {
		_, err := installment.New(id, "secret")
		require.ErrorIs(t, err, installment.ErrInvalidStoreID, "%q", id)
		assert.NotContains(t, err.Error(), "MARK")
	}
	// What an HTTP header can carry is the bank's to judge.
	for _, id := range []string{"test_store_with_confirm", "my store", "a\tb", "магазин"} {
		_, err := installment.New(id, "secret")
		require.NoError(t, err, "%q", id)
	}
}

// The spec documents 201, and that a repeated store_order_id returns the id
// of the existing order without naming the status.
func TestCreateOrder_200WithAnIDIsAnOrder(t *testing.T) {
	const id = "fa4a8249-336e-4e6d-9b85-79bc8be62377"
	order, err := clientReturning(t, http.StatusOK, `{"order_id":"`+id+`"}`).CreateOrder(t.Context(), minimumsOrder())
	require.NoError(t, err)
	assert.Equal(t, id, order.OrderID)

	for _, body := range []string{`{}`, ``, `{"order_id":" "}`} {
		_, err = clientReturning(t, http.StatusOK, body).CreateOrder(t.Context(), minimumsOrder())
		require.ErrorIs(t, err, installment.ErrIncompleteResponse, body)
	}
	for _, status := range []int{http.StatusAccepted, http.StatusNoContent, http.StatusConflict} {
		_, err = clientReturning(t, status, `{"order_id":"`+id+`"}`).CreateOrder(t.Context(), minimumsOrder())
		var apiErr *installment.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, status, apiErr.StatusCode)
	}
	// The bank says why there is no order.
	for _, status := range []int{http.StatusOK, http.StatusCreated} {
		_, err = clientReturning(t, status, `{"message":"limit\nis used up","phone":"MARK"}`).CreateOrder(t.Context(), minimumsOrder())
		require.ErrorIs(t, err, installment.ErrIncompleteResponse)
		require.EqualError(t, err, "installment: incomplete response: no order_id: limit\\nis used up; the operation may have been done")
	}
	_, err = clientReturning(t, http.StatusOK, `{"message":{"a":"MARK"}}`).CreateOrder(t.Context(), minimumsOrder())
	require.EqualError(t, err, "installment: incomplete response: no order_id; the operation may have been done")
}

// Only for an order: the spec makes a 201 with an id the proof of a cart.
func TestCreateQRCart_200IsNotACart(t *testing.T) {
	c := clientReturning(t, http.StatusOK, `{"id":"fa4a8249-336e-4e6d-9b85-79bc8be62377"}`)
	for _, err := range []error{
		errOf(c.CreateQRCartWithResponse(t.Context(), validCart())),
		c.CreateQRCart(t.Context(), validCart()), //nolint:staticcheck // deprecated
	} {
		var apiErr *installment.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusOK, apiErr.StatusCode)
	}
}

// After confirm, reject and return the work may be done, so every error of
// an accepted call says what to do instead of a repeat.
func TestIncompleteAnswerSaysToReadTheState(t *testing.T) {
	want := map[string]string{
		"ConfirmOrder": "the bank may have confirmed the order: read its state with OrderState before repeating",
		"RejectOrder":  "the bank may have cancelled the order: read its state with OrderState before repeating",
		"ReturnOrder":  "the bank may have made the return: read the order with OrderData before repeating",
	}
	for _, c := range callsWithResponseBody() {
		for _, body := range []string{`{}`, ``, `null`, `{"order_id":`, `[]`, `{"order_id":5,"status":5}`, `{"state":"SUCCESS"}`} {
			t.Run(c.name+"/"+body, func(t *testing.T) {
				_, err := c.call(clientReturning(t, c.status, body))
				if want[c.name] == "" {
					if err != nil {
						assert.NotContains(t, err.Error(), "the bank may have")
						assert.Equal(t, strings.Contains(err.Error(), "may have been done"), monobank.MayHaveBeenDone(err), "%v", err)
					}

					return
				}
				require.ErrorIs(t, err, installment.ErrIncompleteResponse)
				assert.ErrorContains(t, err, want[c.name])
				assert.True(t, monobank.MayHaveBeenDone(err))
			})
		}
		if want[c.name] == "" {
			continue
		}
		// A refusal is a known outcome.
		_, err := c.call(clientReturning(t, http.StatusBadRequest, `{"message":"no"}`))
		require.EqualError(t, err, "installment: 400: no")
		assert.False(t, monobank.MayHaveBeenDone(err))
	}
}

func letterWith(t *testing.T, body string) (*installment.OrderData, error) {
	t.Helper()
	req := &installment.OrderDataRequest{OrderID: "o"}
	v1, err1 := clientReturning(t, http.StatusOK, body).GuaranteeLetterData(t.Context(), req)
	v2, err2 := clientReturning(t, http.StatusOK, body).GuaranteeLetterDataV2(t.Context(), req)
	assert.Equal(t, v1, v2)
	assert.Equal(t, err1, err2)

	return v2, err2
}

// Every text field of the letter, sent as a number, is the text of that
// number: the signature covers the values as they came. n in the body below
// is replaced with a number of its own, so a swapped field shows.
func TestLetter_numbersAreReadAsText(t *testing.T) {
	const body = `{
  "header":{"request_id":101,"answer_datetime":102,"from_organization":103,"organization_id":104,
    "contract_number":105,"contract_date":106},
  "expansion":{
    "customer":{"first_name":201,"last_name":202,"middle_name":203,"inn":1.50,"document":{
      "passport":{"number":301,"issued":302,"date_of_issue":303,"series":304},
      "residence_permit":{"number":311,"issued":312,"date_of_issue":313,"series":314},
      "international_passport":{"number":321,"date_of_issue":322,"series":323,"valid_until":324},
      "id_card":{"number":331,"issued":332,"date_of_issue":333,"valid_until":334,"registry_number":335}}},
    "invoice":{"invoice_number":401,"invoice_date":402,"invoice_amount":3500.50},
    "payment_destination":{"dest_id":501,"dest_name":502,"dest_mfo":503,"dest_bank_name":504,"dest_acc_number":26000000000123456789},
    "bank":{"agreement":601,"agreement_date":602,"credit_amount":1E+3,"customer_pay_amount":-0.0,"product_types":603,
      "bank_id":604,"bank_name":605,"bank_executive":606,"available_parts_count":7,"credit_product":607},
    "sign":701,"stamp":702}}`
	got, err := letterWith(t, body)
	require.NoError(t, err)
	assert.Equal(t, &installment.OrderData{
		Header: installment.Header{RequestID: "101", AnswerDatetime: "102", FromOrganization: "103",
			OrganizationID: "104", ContractNumber: "105", ContractDate: "106"},
		Expansion: installment.Expansion{
			Customer: &installment.Customer{FirstName: "201", LastName: "202", MiddleName: "203", INN: "1.50",
				Document: &installment.ClientDocuments{
					Passport:        &installment.PassportOrResidencePermitDocument{Number: "301", Issued: "302", DateOfIssue: "303", Series: "304"},
					ResidencePermit: &installment.PassportOrResidencePermitDocument{Number: "311", Issued: "312", DateOfIssue: "313", Series: "314"},
					InternationalPassport: &installment.InternationalPassport{
						Number: "321", DateOfIssue: "322", Series: "323", ValidUntil: "324"},
					IDCard: &installment.IDCardDocument{
						Number: "331", Issued: "332", DateOfIssue: "333", ValidUntil: "334", RegistryNumber: "335"},
				}},
			Invoice: &installment.Invoice{InvoiceNumber: "401", InvoiceDate: "402",
				InvoiceAmount: installment.NewMoney(3500, 50), InvoiceAmountRaw: "3500.50"},
			PaymentDestination: &installment.Payment{DestID: "501", DestName: "502", DestMFO: "503",
				DestBankName: "504", DestAccNo: "26000000000123456789"},
			Bank: &installment.Bank{Agreement: "601", AgreementDate: "602",
				CreditAmount: installment.NewMoney(1000, 0), CreditAmountRaw: "1E+3", CustomerPayAmountRaw: "-0.0",
				ProductTypes: "603", BankID: "604", BankName: "605", BankExecutive: "606",
				AvailablePartsCount: 7, CreditProduct: "607"},
			Sign: "701", Stamp: "702",
		},
	}, got)
	// The order of the spec: customer, invoice, payment_destination, header, bank.
	assert.Equal(t, "202"+"201"+"203"+"304"+"301"+"302"+"303"+"1.50"+"401"+"402"+"3500.50"+
		"501"+"502"+"503"+"504"+"26000000000123456789"+"102"+"601"+"602"+"1E+3"+"-0.0"+"604"+"605"+"606", got.SignedString())
}

// An amount that is no whole number of kopecks costs its Money, not the letter.
func TestLetter_oddAmountKeepsItsText(t *testing.T) {
	for raw, text := range map[string]string{
		`3500.005`: "3500.005", `"3500.005"`: "3500.005", `"3 500,00"`: "3 500,00", `"1.00x"`: "1.00x",
		`""`: "", `"\u0031"`: "1", `99999999999999999999`: "99999999999999999999",
	} {
		t.Run(raw, func(t *testing.T) {
			got, err := letterWith(t, `{"header":{"request_id":"r"},"expansion":{"invoice":{"invoice_amount":`+raw+
				`,"invoice_number":"n"},"bank":{"credit_amount":`+raw+`,"customer_pay_amount":`+raw+`,"bank_id":"b"}}}`)
			require.NoError(t, err)
			want := installment.Money{}
			if text == "1" {
				want = installment.NewMoney(1, 0)
			}
			inv, bank := got.Expansion.Invoice, got.Expansion.Bank
			assert.Equal(t, installment.Invoice{InvoiceNumber: "n", InvoiceAmount: want, InvoiceAmountRaw: text}, *inv)
			assert.Equal(t, installment.Bank{BankID: "b", CreditAmount: want, CreditAmountRaw: text,
				CustomerPayAmount: want, CustomerPayAmountRaw: text}, *bank)
			assert.Equal(t, "n"+text+text+text+"b", got.SignedString())
		})
	}
	// A decode into a used value does not keep the old amount next to a new text.
	inv := installment.Invoice{InvoiceAmount: installment.NewMoney(5, 0), InvoiceAmountRaw: "5"}
	require.NoError(t, json.Unmarshal([]byte(`{"invoice_amount":0.001}`), &inv))
	assert.Equal(t, installment.Invoice{InvoiceAmountRaw: "0.001"}, inv)
	// An amount that is not in the JSON is left as it was, like any field.
	inv = installment.Invoice{InvoiceAmount: installment.NewMoney(5, 0)}
	require.NoError(t, json.Unmarshal([]byte(`{"invoice_number":"n"}`), &inv))
	assert.Equal(t, installment.Invoice{InvoiceNumber: "n", InvoiceAmount: installment.NewMoney(5, 0)}, inv)
}

// The two public UnmarshalJSON follow encoding/json: a field that is not in
// the JSON keeps its value.
func TestLetter_emptyObjectKeepsTheFields(t *testing.T) {
	inv := installment.Invoice{InvoiceNumber: "n", InvoiceDate: "d", InvoiceAmount: installment.NewMoney(5, 1), InvoiceAmountRaw: "5.010"}
	bank := installment.Bank{Agreement: "a", AgreementDate: "b", CreditAmount: installment.NewMoney(6, 0), CreditAmountRaw: "6",
		CustomerPayAmount: installment.NewMoney(7, 0), CustomerPayAmountRaw: "7.0", ProductTypes: "c", BankID: "d", BankName: "e",
		BankExecutive: "f", AvailablePartsCount: 8, CreditProduct: "g"}
	for _, v := range []reflect.Value{reflect.ValueOf(inv), reflect.ValueOf(bank)} {
		for i := range v.NumField() {
			assert.False(t, v.Field(i).IsZero(), v.Type().Field(i).Name)
		}
	}
	gotInv, gotBank := inv, bank
	require.NoError(t, json.Unmarshal([]byte(`{}`), &gotInv))
	require.NoError(t, json.Unmarshal([]byte(`{}`), &gotBank))
	assert.Equal(t, inv, gotInv)
	assert.Equal(t, bank, gotBank)
}

func TestLetter_partsCount(t *testing.T) {
	for raw, want := range map[string]int{`7`: 7, `"7"`: 7, `" 7 "`: 7, `"\t7\n"`: 7, `""`: 0, `"  "`: 0, `null`: 0} {
		got, err := letterWith(t, `{"header":{"request_id":"r"},"expansion":{"bank":{"available_parts_count":`+raw+`}}}`)
		require.NoError(t, err, raw)
		assert.Equal(t, want, got.Expansion.Bank.AvailablePartsCount, raw)
	}
}

// A public UnmarshalJSON would be promoted into a struct that embeds the
// type and take the place of the decoding of its other fields.
func TestEmbeddedTypesKeepTheFieldsBeside(t *testing.T) {
	var v struct {
		installment.Header
		installment.ReportOrder
		Own string `json:"own"`
	}
	require.NoError(t, json.Unmarshal([]byte(`{"request_id":"r","order_id":"o","own":"x"}`), &v))
	assert.Equal(t, "r", v.RequestID)
	assert.Equal(t, "o", v.OrderID)
	assert.Equal(t, "x", v.Own)
	unmarshaler := reflect.TypeFor[json.Unmarshaler]()
	for _, typ := range []reflect.Type{
		reflect.TypeFor[installment.Header](), reflect.TypeFor[installment.Expansion](), reflect.TypeFor[installment.OrderData](),
		reflect.TypeFor[installment.Customer](), reflect.TypeFor[installment.ClientDocuments](), reflect.TypeFor[installment.Payment](),
		reflect.TypeFor[installment.PassportOrResidencePermitDocument](), reflect.TypeFor[installment.IDCardDocument](),
		reflect.TypeFor[installment.InternationalPassport](), reflect.TypeFor[installment.ReportOrder](),
	} {
		assert.False(t, reflect.PointerTo(typ).Implements(unmarshaler), typ.Name())
	}
}

func TestLetter_absentAndNull(t *testing.T) {
	for _, body := range []string{
		`{"header":{"request_id":"r"},"expansion":{"invoice":{},"bank":{},"customer":{}}}`,
		`{"header":{"request_id":"r","contract_date":null},"expansion":{"sign":null,"customer":{"inn":null,"document":null},
		  "invoice":{"invoice_number":null,"invoice_amount":null},
		  "bank":{"bank_id":null,"credit_amount":null,"customer_pay_amount":null,"available_parts_count":null}}}`,
	} {
		got, err := letterWith(t, body)
		require.NoError(t, err)
		assert.Equal(t, &installment.OrderData{Header: installment.Header{RequestID: "r"}, Expansion: installment.Expansion{
			Customer: &installment.Customer{}, Invoice: &installment.Invoice{}, Bank: &installment.Bank{},
		}}, got)
		assert.Empty(t, got.SignedString())
	}
}

// A value of a type that has no text fails the letter: the string for the
// signature would miss it.
func TestLetter_otherTypesNameTheField(t *testing.T) {
	for body, field := range map[string]string{
		`{"header":{"answer_datetime":true}}`:                                              "header.answer_datetime",
		`{"expansion":{"customer":{"inn":["BODY-MARK"]}}}`:                                 "expansion.customer.inn",
		`{"expansion":{"customer":{"document":{"id_card":{"number":{"a":"BODY-MARK"}}}}}}`: "expansion.customer.document.id_card.number",
		`{"expansion":{"invoice":{"-":true},"stamp":false}}`:                               "expansion.stamp",
		`{"expansion":{"sign":false}}`:                                                     "expansion.sign",
		`{"expansion":{"invoice":{"invoice_amount":true}}}`:                                "expansion.invoice.invoice_amount",
		`{"expansion":{"bank":{"credit_amount":{"a":"BODY-MARK"}}}}`:                       "expansion.bank.credit_amount",
		`{"expansion":{"bank":{"customer_pay_amount":["BODY-MARK"]}}}`:                     "expansion.bank.customer_pay_amount",
		`{"expansion":{"bank":{"available_parts_count":"BODY-MARK"}}}`:                     "expansion.bank.available_parts_count",
		`{"expansion":{"bank":{"available_parts_count":7.5}}}`:                             "expansion.bank.available_parts_count",
	} {
		t.Run(field, func(t *testing.T) {
			got, err := letterWith(t, body)
			require.ErrorIs(t, err, installment.ErrIncompleteResponse)
			assert.Nil(t, got)
			assert.ErrorContains(t, err, `"`+field+`"`)
			assert.NotContains(t, err.Error(), "BODY-MARK")
			assert.NotContains(t, err.Error(), "7.5")
		})
	}
}

func TestDailyReport_commissionPercent(t *testing.T) {
	for raw, want := range map[string]float64{
		`2.5`: 2.5, `"2.5"`: 2.5, `"25e-1"`: 2.5, `0`: 0, `"-0.5"`: -0.5, `null`: 0, `"\u0032"`: 2,
	} {
		t.Run(raw, func(t *testing.T) {
			got, err := clientReturning(t, http.StatusOK, `{"orders":[{"order_id":"o","pay_parts":3,"commission_percent":`+raw+
				`,"total_sum":100,"transferred_sum":97.49,"commission":2.51}]}`).DailyReport(t.Context(), "2026-05-13")
			require.NoError(t, err)
			assert.Equal(t, []installment.ReportOrder{{OrderID: "o", PayParts: 3, CommissionPercent: want,
				TotalSum: uah(10000), TransferredSum: uah(9749), Commission: uah(251)}}, got)
		})
	}
	for _, raw := range []string{`""`, `" "`, `"2,5"`, `"2.5%"`, `"NaN"`, `"Inf"`, `"0x1p-2"`, `"1_0"`, `"+5"`, `"2.5 "`, `" 2.5"`,
		`"null"`, `true`, `{}`, `[2.5]`, `1e999`, `"1e999"`} {
		t.Run(raw, func(t *testing.T) {
			got, err := clientReturning(t, http.StatusOK, `{"orders":[{"order_id":"o","commission_percent":`+raw+`,"total_sum":1,"transferred_sum":1,"commission":1}]}`).
				DailyReport(t.Context(), "2026-05-13")
			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Zero(t, got[0].CommissionPercent)
		})
	}
}

// The text of an unreadable answer names the field, never a value.
func TestDecodeErrorsNameTheField(t *testing.T) {
	report := func(c *installment.Client) error { return errOf(c.DailyReport(context.Background(), "2026-05-13")) }
	data := func(c *installment.Client) error { return errOf(c.OrderData(context.Background(), "o")) }
	order := func(c *installment.Client) error { return errOf(c.CreateOrder(context.Background(), minimumsOrder())) }
	state := func(c *installment.Client) error { return errOf(c.OrderState(context.Background(), "o")) }
	const pre = "installment: incomplete response: decode response: "
	for _, c := range []struct {
		body string
		call func(*installment.Client) error
		want string
	}{
		{`{"total_sum":"4149123412341234x"}`, data, pre + `field "total_sum": installment: invalid money value: not a decimal number`},
		{`{"total_sum":4149123412.341}`, data, pre + `field "total_sum": installment: invalid money value: more than 2 decimal places`},
		{`{"total_sum":""}`, data, pre + `field "total_sum": installment: invalid money value: not a decimal number`},
		{`{"reverse_list":[{"sum":1},{"sum":41491234e30}]}`, data, "installment: incomplete response: return 2: sum: installment: invalid money value: out of range"},
		{`{"orders":[{"order_id":"o","total_sum":1,"transferred_sum":1,"commission":true}]}`, report,
			"installment: incomplete response: operation 1: commission: installment: invalid money value: not a decimal number"},
		{`{"orders":"4149"}`, report, pre + `field "orders" is not a list`},
		{`{"orders":[{"order_id":"o"},"4149"]}`, report, "installment: incomplete response: operation 1: no total_sum; operation 2: not an object"},
		{`{"order_id":4149}`, order, pre + `field "order_id" is not text; the operation may have been done`},
		// Only the last value of a repeated key is looked at.
		{`{"order_id":4149,"order_id":"i"}`, state, pre + "a field has a value of another type"},
		{`["4149"]`, order, pre + "not a JSON object; the operation may have been done"},
		{`["4149"]`, data, pre + "not a JSON object"},
		{`{"total_sum":4149,Ж`, data, pre + "not JSON (offset "},
	} {
		t.Run(c.body, func(t *testing.T) {
			err := c.call(clientReturning(t, http.StatusOK, c.body))
			// The offset is a detail of the Go version.
			if c.want == pre+"not JSON (offset " {
				assert.Regexp(t, regexp.QuoteMeta(c.want)+`\d+\)$`, err.Error())

				return
			}
			require.EqualError(t, err, c.want)
		})
	}
}

// The error of a type of its own keeps its place in the chain, without the
// value there either.
func TestDecodeErrorChainHasNoValue(t *testing.T) {
	_, err := clientReturning(t, http.StatusOK, `{"fully_paid":4149.5}`).CheckPaid(t.Context(), "o")
	var typeErr *json.UnmarshalTypeError
	require.ErrorAs(t, err, &typeErr)
	assert.Equal(t, "fully_paid", typeErr.Field)
	assert.Equal(t, "number", typeErr.Value)
	_, err = installment.ParseCallback([]byte(`{"order_id":"o","state":4149}`))
	require.EqualError(t, err, `installment: incomplete response: parse callback: field "state" is not text`)
	_, err = installment.ParseCallback([]byte(`{"order_id":Ж`))
	assert.Regexp(t, `^installment: incomplete response: parse callback: not JSON \(offset \d+\)$`, err.Error())
	var syntaxErr *json.SyntaxError
	require.ErrorAs(t, err, &syntaxErr)
}

func TestParseCallback_blankText(t *testing.T) {
	for _, body := range []string{
		`{"order_id":" ","state":"FAIL"}`, `{"order_id":"\t\r\n","state":"FAIL"}`, `{"order_id":"\u00a0","state":"FAIL"}`,
		`{"order_id":"o","state":" "}`, `{"order_id":"o","state":"\n"}`,
	} {
		info, err := installment.ParseCallback([]byte(body))
		require.ErrorIs(t, err, installment.ErrIncompleteResponse, body)
		assert.Nil(t, info)
	}
	info, err := installment.ParseCallback([]byte(`{"order_id":" o ","state":" FAIL "}`))
	require.NoError(t, err)
	assert.Equal(t, installment.OrderStateInfo{OrderID: " o ", State: " FAIL "}, *info)
}

// RFC 9110, section 15.5.6: a 405 must have Allow.
func TestCallbackHandler_405HasAllow(t *testing.T) {
	c, err := installment.New("store", "secret")
	require.NoError(t, err)
	h, err := installment.NewCallbackHandler(installment.CallbackHandlerOptions{
		Client: c, OnEvent: func(context.Context, *installment.OrderStateInfo) error { return nil },
	})
	require.NoError(t, err)
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/", nil))
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
		assert.Equal(t, []string{http.MethodPost}, w.Header().Values("Allow"))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", nil))
	assert.Empty(t, w.Header().Values("Allow"))
}

func TestAcceptHeader(t *testing.T) {
	var accept []string
	cli, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		accept = r.Header.Values("Accept")
		_, _ = w.Write([]byte("%PDF-1.7"))
	})
	_, err := cli.GuaranteeLetterPDF(t.Context(), &installment.OrderDataRequest{OrderID: "o"})
	require.NoError(t, err)
	// The spec's types of the 200 and of the errors.
	assert.Equal(t, []string{"application/pdf, application/json"}, accept)
	_, err = cli.OrderState(t.Context(), "o")
	require.Error(t, err)
	assert.Equal(t, []string{"application/json"}, accept)
}

func TestEmptyOptionalGroupsAreLeftOut(t *testing.T) {
	var body map[string]json.RawMessage
	cli, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		body = nil
		assert.NoError(t, json.Unmarshal(b, &body))
		_, _ = w.Write([]byte(`{"order_id":"o","status":"OK"}`))
	})
	zero := installment.Money{}

	order := minimumsOrder()
	params, merchant := &installment.CreateAdditionalParams{}, &installment.FinancialCompanyMerchantInfo{}
	order.AdditionalParams, order.FinancialCompanyMerchantInfo = params, merchant
	require.NoError(t, errOf(cli.CreateOrder(t.Context(), order)))
	assert.NotContains(t, body, "additional_params")
	assert.NotContains(t, body, "financial_company_merchant_info")
	assert.Same(t, params, order.AdditionalParams, "the caller's request is unchanged")
	assert.Same(t, merchant, order.FinancialCompanyMerchantInfo, "the caller's request is unchanged")
	order.AdditionalParams = &installment.CreateAdditionalParams{NDS: &zero}
	order.FinancialCompanyMerchantInfo = &installment.FinancialCompanyMerchantInfo{StoreName: "s"}
	require.NoError(t, errOf(cli.CreateOrder(t.Context(), order)))
	assert.JSONEq(t, `{"nds":0.00}`, string(body["additional_params"]), "a zero that was set is sent")
	assert.JSONEq(t, `{"store_name":"s"}`, string(body["financial_company_merchant_info"]))

	ret := &installment.ReturnRequest{OrderID: "o", StoreReturnID: "r", Sum: installment.NewMoney(1, 0),
		AdditionalParams: &installment.ReturnAdditionalParams{}}
	require.NoError(t, errOf(cli.ReturnOrder(t.Context(), ret)))
	assert.NotContains(t, body, "additional_params")
	assert.NotNil(t, ret.AdditionalParams, "the caller's request is unchanged")
	ret.AdditionalParams.NDS = &zero
	require.NoError(t, errOf(cli.ReturnOrder(t.Context(), ret)))
	assert.JSONEq(t, `{"nds":0.00}`, string(body["additional_params"]))

	letter := &installment.OrderDataRequest{OrderID: "o", Invoice: &installment.OrderDataRequestInvoice{}}
	for name, call := range map[string]func() error{
		"PDF": func() error { return errOf(cli.GuaranteeLetterPDF(t.Context(), letter)) },
		"v1":  func() error { return errOf(cli.GuaranteeLetterData(t.Context(), letter)) },
		"v2":  func() error { return errOf(cli.GuaranteeLetterDataV2(t.Context(), letter)) },
	} {
		body = nil
		_ = call() // the PDF call refuses this answer
		assert.Contains(t, body, "order_id", name)
		assert.NotContains(t, body, "invoice", name)
		assert.NotNil(t, letter.Invoice, "the caller's request is unchanged")
	}
}

func TestSignAndStampAreMasked(t *testing.T) {
	e := installment.Expansion{Sign: "MARKsign", Stamp: "MARKstamp"}
	assert.Equal(t, "{sign:*** stamp:***}", fmt.Sprint(e))
	assert.Equal(t, "{sign: stamp:***}", fmt.Sprint(installment.Expansion{Stamp: strings.Repeat("x", 9)}))
	assert.NotContains(t, printedAll(installment.OrderData{Expansion: e}), "MARK")
}

func TestOrderStateInfo_IsWaitingForStoreConfirm(t *testing.T) {
	for _, state := range []installment.OrderState{"", installment.StateInProcess, installment.StateSuccess, installment.StateFail} {
		for _, sub := range []installment.OrderSubState{
			"", installment.SubWaitingForStoreConfirm, installment.SubWaitingForClient, installment.SubActive,
		} {
			// The spec's table has the sub-state under IN_PROCESS only.
			want := state == "IN_PROCESS" && sub == "WAITING_FOR_STORE_CONFIRM"
			got := installment.OrderStateInfo{State: state, OrderSubState: sub}.IsWaitingForStoreConfirm()
			assert.Equal(t, want, got, "%s/%s", state, sub)
		}
	}
}
