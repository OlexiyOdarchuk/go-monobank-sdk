package installment_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

func answering(t *testing.T, status int, body string) *installment.Client {
	t.Helper()
	c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})

	return c
}

func uah(kopecks int64) installment.Money { return installment.MoneyFromKopecks(kopecks) }

// The spec has one status of a return, "OK".
func TestReturnOrder_statusOtherThanOK(t *testing.T) {
	in := &installment.ReturnRequest{OrderID: "o", StoreReturnID: "RET-1", Sum: uah(100)}
	for body, want := range map[string]struct {
		status string // of the result beside the error; "" for no result
		says   []string
	}{
		`{"status":"FAIL","message":"сума\nзавелика"}`: {"FAIL", []string{"FAIL", `сума\nзавелика`}},
		`{"status":"ok"}`:                    {"ok", []string{"ok"}},
		`{"status":5,"message":[1]}`:         {"5", []string{"5"}},
		`{"status":" OK "}`:                  {" OK ", []string{"status "}},
		`{"status":" ","message":"чекайте"}`: {"", []string{"no status"}},
		`{"status":{},"message":"чекайте"}`:  {"", []string{"no status"}},
		`{"status":["OK"]}`:                  {"", []string{"no status"}},
	} {
		got, err := answering(t, http.StatusOK, body).ReturnOrder(t.Context(), in)
		require.ErrorIs(t, err, installment.ErrIncompleteResponse, body)
		for _, text := range append(want.says, "the bank may have made the return") {
			assert.ErrorContains(t, err, text)
		}
		if want.status == "" {
			assert.Nil(t, got, body)
		} else {
			assert.Equal(t, &installment.ReturnResponse{Status: want.status}, got)
		}
	}
	for _, body := range []string{`{"status":"OK"}`, `{"status":"OK","message":5}`} {
		got, err := answering(t, http.StatusOK, body).ReturnOrder(t.Context(), in)
		require.NoError(t, err, body)
		assert.Equal(t, &installment.ReturnResponse{Status: "OK"}, got)
	}
}

func TestConfirmReject_anotherOrder(t *testing.T) {
	for name, call := range map[string]func(*installment.Client, context.Context, string) (*installment.OrderStateInfo, error){
		"confirmed": (*installment.Client).ConfirmOrder, "cancelled": (*installment.Client).RejectOrder,
	} {
		c := answering(t, http.StatusOK, `{"order_id":"FA4A8249-336E-4E6D-9B85-79BC8BE62377","state":"SUCCESS","order_sub_state":"ACTIVE"}`)
		got, err := call(c, t.Context(), "ab-mine")
		require.ErrorIs(t, err, installment.ErrIncompleteResponse)
		require.ErrorContains(t, err, "another order_id")
		require.ErrorContains(t, err, "the bank may have "+name)
		assert.NotContains(t, err.Error(), "FA4A8249")
		assert.NotContains(t, err.Error(), "ab-mine")
		assert.Nil(t, got)

		for _, same := range []string{"FA4A8249-336E-4E6D-9B85-79BC8BE62377", "fa4a8249-336e-4e6d-9b85-79bc8be62377"} { // a UUID has either case
			_, err = call(c, t.Context(), same)
			require.NoError(t, err, same)
		}
	}
}

func TestOrderState_anotherOrder(t *testing.T) {
	c := answering(t, http.StatusOK, `{"order_id":"o-1","state":"SUCCESS","order_sub_state":"ACTIVE"}`)
	got, err := c.OrderState(t.Context(), "O-1") // not a UUID, so the case counts
	require.EqualError(t, err, "installment: incomplete response: the answer has another order_id")
	require.ErrorIs(t, err, installment.ErrIncompleteResponse)
	assert.Nil(t, got)
	_, err = c.OrderState(t.Context(), "o-1")
	require.NoError(t, err)
}

func TestOrderState_oddFields(t *testing.T) {
	for _, value := range []string{`5`, `null`, `{"a":1}`, `["ACTIVE"]`, `true`} {
		body := `{"order_id":"o","state":"SUCCESS","order_sub_state":` + value + `,"message":` + value + `}`
		want := &installment.OrderStateInfo{OrderID: "o", State: installment.StateSuccess}
		got, err := answering(t, http.StatusOK, body).OrderState(t.Context(), "o")
		require.NoError(t, err, body)
		assert.Equal(t, want, got)
		got, err = installment.ParseCallback([]byte(body))
		require.NoError(t, err, body)
		assert.Equal(t, want, got)
	}
	for _, body := range []string{`{"order_id":5,"state":"SUCCESS"}`, `{"order_id":"o","state":5}`} {
		_, err := answering(t, http.StatusOK, body).OrderState(t.Context(), "o")
		require.ErrorIs(t, err, installment.ErrIncompleteResponse, body)
		_, err = installment.ParseCallback([]byte(body))
		require.ErrorIs(t, err, installment.ErrIncompleteResponse, body)
	}
}

func TestDailyReport_rows(t *testing.T) {
	const good = `{"order_id":"1","total_sum":10.5,"transferred_sum":"9.5","commission":0,"pay_parts":3}`
	first := installment.ReportOrder{OrderID: "1", TotalSum: uah(1050), TransferredSum: uah(950), PayParts: 3}
	for name, tc := range map[string]struct {
		row  string
		want *installment.ReportOrder
		says string
		is   error
	}{
		"odd fields": {`{"order_id":2,"invoice_number":5,"order_date":{},"pay_parts":"many","commission_percent":[],` +
			`"operation_timestamp":false,"odb_contract_number":[1],"total_sum":1,"transferred_sum":1,"commission":0.5}`,
			&installment.ReportOrder{OrderID: "2", InvoiceNumber: "5", TotalSum: uah(100), TransferredSum: uah(100), Commission: uah(50)}, "", nil},
		"not an object": {`"SECRET"`, nil, "operation 2: not an object", installment.ErrIncompleteResponse},
		"a number":      {`5`, nil, "operation 2: not an object", installment.ErrIncompleteResponse},
		"null":          {`null`, nil, "operation 2: null, not an object", installment.ErrIncompleteResponse},
		"no order_id": {`{"total_sum":1,"transferred_sum":1,"commission":1}`, nil,
			"operation 2: no order_id", installment.ErrIncompleteResponse},
		"order_id blank": {`{"order_id":" ","total_sum":1,"transferred_sum":1,"commission":1}`, nil,
			"operation 2: no order_id", installment.ErrIncompleteResponse},
		"no total_sum": {`{"order_id":"2","transferred_sum":1,"commission":1}`, nil,
			"operation 2: no total_sum", installment.ErrIncompleteResponse},
		"transferred_sum null": {`{"order_id":"2","total_sum":1,"transferred_sum":null,"commission":1}`, nil,
			"operation 2: no transferred_sum", installment.ErrIncompleteResponse},
		"commission a text": {`{"order_id":"2","total_sum":1,"transferred_sum":1,"commission":"SECRET"}`, nil,
			"operation 2: commission: ", installment.ErrInvalidMoney},
		"part of a kopeck": {`{"order_id":"2","total_sum":1.005,"transferred_sum":1,"commission":1}`, nil,
			"operation 2: total_sum: ", installment.ErrInvalidMoney},
		"sum an object": {`{"order_id":"2","total_sum":{"SECRET":1},"transferred_sum":1,"commission":1}`, nil,
			"operation 2: total_sum: ", installment.ErrInvalidMoney},
	} {
		t.Run(name, func(t *testing.T) {
			c := answering(t, http.StatusOK, `{"orders":[`+good+`,`+tc.row+`,`+good+`]}`)
			got, err := c.DailyReport(t.Context(), "2026-05-13")
			want := []installment.ReportOrder{first}
			if tc.want != nil {
				want = append(want, *tc.want)
			}
			assert.Equal(t, append(want, first), got)
			if tc.says == "" {
				require.NoError(t, err)

				return
			}
			require.ErrorIs(t, err, installment.ErrIncompleteResponse)
			require.ErrorIs(t, err, tc.is)
			require.ErrorContains(t, err, tc.says)
			assert.NotContains(t, err.Error(), "SECRET")
		})
	}
	got, err := answering(t, http.StatusOK, `{"orders":[`+strings.Repeat(`{"order_id":"x"},`, 5)+good+`]}`).
		DailyReport(t.Context(), "2026-05-13")
	assert.Len(t, got, 1)
	assert.ErrorContains(t, err, "operation 1: no total_sum; operation 2: no total_sum; operation 3: no total_sum; and 2 more")
}

func TestOrderData_oddFields(t *testing.T) {
	const good = `{"sum":1.5,"timestamp":"t"}`
	first := installment.Reverse{Sum: uah(150), Timestamp: "t"}
	for list, tc := range map[string]struct {
		want []installment.Reverse
		says string
		is   error
	}{
		`null`: {nil, "", nil},
		`[]`:   {[]installment.Reverse{}, "", nil},
		`[` + good + `,{"sum":"2","timestamp":5}]`: {[]installment.Reverse{first, {Sum: uah(200), Timestamp: "5"}}, "", nil},
		`{"a":1}`: {nil, "reverse_list is not a list", installment.ErrIncompleteResponse},
		`[` + good + `,{"timestamp":"t"},` + good + `]`: {
			[]installment.Reverse{first, first}, "return 2: no sum", installment.ErrIncompleteResponse},
		`[{"sum":"SECRET"},` + good + `]`: {[]installment.Reverse{first}, "return 1: sum: ", installment.ErrInvalidMoney},
		`["SECRET",` + good + `]`:         {[]installment.Reverse{first}, "return 1: not an object", installment.ErrIncompleteResponse},
		`[` + good + `,null]`:             {[]installment.Reverse{first}, "return 2: null, not an object", installment.ErrIncompleteResponse},
	} {
		body := `{"total_sum":10.5,"source":5,"invoice_number":7,"invoice_date":{},"point_id":[],"store_order_id":"s",` +
			`"create_timestamp":true,"maskedCard":{},"iban":[1],"reverse_list":` + list + `}`
		got, err := answering(t, http.StatusOK, body).OrderData(t.Context(), "o")
		assert.Equal(t, &installment.OrderShortInfo{
			TotalSum: uah(1050), Source: "5", InvoiceNumber: "7", StoreOrderID: "s", ReverseList: tc.want,
		}, got, list)
		if tc.says == "" {
			require.NoError(t, err)

			continue
		}
		require.ErrorIs(t, err, installment.ErrIncompleteResponse, list)
		require.ErrorIs(t, err, tc.is, list)
		require.ErrorContains(t, err, tc.says)
		assert.NotContains(t, err.Error(), "SECRET")
	}
	for _, sum := range []string{`"SECRET"`, `{}`, `1.005`} {
		got, err := answering(t, http.StatusOK, `{"store_order_id":"s","total_sum":`+sum+`}`).OrderData(t.Context(), "o")
		require.ErrorIs(t, err, installment.ErrInvalidMoney, sum)
		assert.Nil(t, got)
	}
}

func TestFlags_oddFields(t *testing.T) {
	for _, value := range []string{`null`, `"yes"`, `5`, `{}`} {
		paid, err := answering(t, http.StatusOK, `{"fully_paid":true,"bank_can_return_money_to_card":`+value+`}`).
			CheckPaid(t.Context(), "o")
		require.NoError(t, err, value)
		assert.Equal(t, &installment.CheckInstallmentsResponse{FullyPaid: true}, paid)
	}
	for client, want := range map[string]*installment.ClientInfo{
		`null`: nil, `5`: nil, `"x"`: nil, `[]`: nil,
		`{"first_name":{},"last_name":"L","inn":123}`: {LastName: "L", INN: "123"},
	} {
		got, err := answering(t, http.StatusOK, `{"found":true,"client":`+client+`}`).
			ValidateClientLegacy(t.Context(), "+380501234561")
		require.NoError(t, err, client)
		assert.Equal(t, &installment.ValidateClientResponse{Found: true, Client: want}, got)
	}
	// What the call is made for is not guessed.
	_, err := answering(t, http.StatusOK, `{"fully_paid":"yes"}`).CheckPaid(t.Context(), "o")
	require.ErrorIs(t, err, installment.ErrIncompleteResponse)
	_, err = answering(t, http.StatusOK, `{"found":"yes"}`).ValidateClientLegacy(t.Context(), "+380501234561")
	require.ErrorIs(t, err, installment.ErrIncompleteResponse)
}

func TestResultCallback_isAnAddress(t *testing.T) {
	order := func(address string) func(*installment.Client) error {
		return func(c *installment.Client) error {
			in := minimumsOrder()
			in.ResultCallback = address

			return errOf(c.CreateOrder(t.Context(), in))
		}
	}
	cart := func(address string) func(*installment.Client) error {
		return func(c *installment.Client) error {
			in := validCart()
			in.ResultCallback = address

			return errOf(c.CreateQRCartWithResponse(t.Context(), in))
		}
	}
	for _, bad := range []string{
		"not a URL", "SECRET", "shop.example.com/callback", "//shop.example.com/callback", "/callback", "https://", "https:///callback", "ftp://shop.example.com/", "https://shop.example.com/a b",
		" https://shop.example.com/callback", "https://shop.example.com:0/", "https://user@shop.example.com/", "https://shop.example.com/#x",
	} {
		assertRefused(t, installment.ErrInvalidResultCallback, order(bad))
		assertRefused(t, installment.ErrInvalidResultCallback, cart(bad))
		_, err := send(t, order(bad))
		assert.NotContains(t, err.Error(), "SECRET")
	}
	assertRefused(t, installment.ErrInvalidResultCallback, order(" "))
	assertRefused(t, installment.ErrEmptyResultCallback, cart(" "))
	for _, good := range []string{
		"https://shop.example.com/callback", "http://127.0.0.1:8080/cb?key=1", "http://localhost/cb", "http://[::1]:8080/cb",
	} {
		for _, call := range []func(*installment.Client) error{order(good), cart(good)} {
			sent, _ := send(t, call)
			require.Len(t, sent, 1, good)
			assert.Contains(t, string(sent[0]), `"result_callback":"`+good+`"`)
		}
	}
	sent, _ := send(t, order(""))
	require.Len(t, sent, 1)
	assert.NotContains(t, string(sent[0]), "result_callback")
}

// The states are those of the spec's table: goods given and the plan active,
// the plan paid in full, the goods returned.
func TestIsPaid(t *testing.T) {
	for body, want := range map[string]bool{
		`"state":"SUCCESS","order_sub_state":"ACTIVE"`:                       true,
		`"state":"SUCCESS","order_sub_state":"DONE"`:                         true,
		`"state":"SUCCESS","order_sub_state":"RETURNED"`:                     false,
		`"state":"SUCCESS"`:                                                  false,
		`"state":"SUCCESS","order_sub_state":""`:                             false,
		`"state":"SUCCESS","order_sub_state":["ACTIVE"]`:                     false,
		`"state":"SUCCESS","order_sub_state":"NEW_ONE"`:                      false,
		`"state":"IN_PROCESS","order_sub_state":"WAITING_FOR_STORE_CONFIRM"`: false,
		`"state":"IN_PROCESS","order_sub_state":"ACTIVE"`:                    false,
		`"state":"FAIL","order_sub_state":"DONE"`:                            false,
	} {
		body = `{"order_id":"o",` + body + `}`
		state, err := answering(t, http.StatusOK, body).OrderState(t.Context(), "o")
		require.NoError(t, err, body)
		assert.Equal(t, want, state.IsPaid(), body)
		callback, err := installment.ParseCallback([]byte(body))
		require.NoError(t, err, body)
		assert.Equal(t, want, callback.IsPaid(), body)
	}
}

// http is refused, but for a loopback host, unless the option allows it. The
// option lifts nothing else.
func TestResultCallback_http(t *testing.T) {
	calls := func(address string) map[string]func(*installment.Client) error {
		order, cart := minimumsOrder(), validCart()
		order.ResultCallback, cart.ResultCallback = address, address

		return map[string]func(*installment.Client) error{
			"CreateOrder":              func(c *installment.Client) error { return errOf(c.CreateOrder(t.Context(), order)) },
			"CreateQRCartWithResponse": func(c *installment.Client) error { return errOf(c.CreateQRCartWithResponse(t.Context(), cart)) },
			"CreateQRCart":             func(c *installment.Client) error { return c.CreateQRCart(t.Context(), cart) },
		}
	}
	const plain = "http://shop.example.com/SECRET"
	for _, tc := range []struct {
		address string
		opts    []installment.Option
		sent    bool
	}{
		{plain, nil, false},
		{"HTTP://10.0.0.5/SECRET", nil, false},
		{"http://localhost.example.com/SECRET", nil, false},
		{plain, []installment.Option{installment.WithInsecureBaseURL(true)}, false},
		{plain, []installment.Option{installment.WithInsecureResultCallback(false)}, false},
		{plain, []installment.Option{installment.WithInsecureResultCallback(true), installment.WithInsecureResultCallback(false)}, false},
		{plain, []installment.Option{installment.WithInsecureResultCallback(true)}, true},
		{"ftp://shop.example.com/SECRET", []installment.Option{installment.WithInsecureResultCallback(true)}, false},
		{"http://user@shop.example.com/SECRET", []installment.Option{installment.WithInsecureResultCallback(true)}, false},
		{"http:///SECRET", []installment.Option{installment.WithInsecureResultCallback(true)}, false},
		{"http://shop.example.com:0/SECRET", []installment.Option{installment.WithInsecureResultCallback(true)}, false},
	} {
		for name, call := range calls(tc.address) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"order_id":"made-1","id":"made-1"}`))
			}))
			c, err := installment.New("s", "k", append([]installment.Option{installment.WithBaseURL(srv.URL)}, tc.opts...)...)
			require.NoError(t, err)
			err = call(c)
			srv.Close()
			if tc.sent {
				require.NoError(t, err, "%s %s", name, tc.address)
				assert.EqualValues(t, 1, requests.Load())

				continue
			}
			require.ErrorIs(t, err, installment.ErrInvalidResultCallback, "%s %s", name, tc.address)
			assert.Zero(t, requests.Load(), "%s %s", name, tc.address)
			assert.NotContains(t, err.Error(), "SECRET")
			assert.NotContains(t, err.Error(), "example.com")
		}
	}
}

// The id stands before the place where the answer broke off.
func TestCreates_idOfABrokenAnswer(t *testing.T) {
	calls := map[string]func(*installment.Client) (string, bool, error){
		"order_id": func(c *installment.Client) (string, bool, error) {
			out, err := c.CreateOrder(t.Context(), minimumsOrder())
			if out == nil {
				return "", false, err
			}

			return out.OrderID, true, err
		},
		"id": func(c *installment.Client) (string, bool, error) {
			out, err := c.CreateQRCartWithResponse(t.Context(), validCart())
			if out == nil {
				return "", false, err
			}

			return out.ID, true, err
		},
	}
	for field, call := range calls {
		for body, found := range map[string]bool{
			`{"` + field + `":"new1","x":"a`:    true,
			`{"` + field + `":"new1"`:           true,
			`{"x":1,"` + field + `":"new1",`:    true,
			`{"` + field + `":"new1"} trailing`: true,
			`{"` + field + `":"new1`:            false, // the end of the id is lost
			`{"` + field + `":" ","x":`:         false,
			`{"x":{"` + field + `":"new1"},`:    false,
		} {
			for _, cut := range []bool{true, false} {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if cut { // the connection breaks before the length is reached
						w.Header().Set("Content-Length", "1000")
					}
					w.WriteHeader(http.StatusCreated)
					_, _ = io.WriteString(w, body)
				}))
				c, err := installment.New("store", "secret", installment.WithBaseURL(srv.URL))
				require.NoError(t, err)
				id, got, err := call(c)
				srv.Close()
				require.ErrorIs(t, err, installment.ErrIncompleteResponse, body)
				require.ErrorContains(t, err, "the operation may have been done")
				assert.NotContains(t, err.Error(), "new1")
				assert.Equal(t, found, got, body)
				if found {
					assert.Equal(t, "new1", id)
				}
			}
		}
	}
}

func TestGuaranteeLetter_withoutFields(t *testing.T) {
	in := &installment.OrderDataRequest{OrderID: "o"}
	for name, call := range map[string]func(*installment.Client) (*installment.OrderData, error){
		"v1": func(c *installment.Client) (*installment.OrderData, error) {
			return c.GuaranteeLetterData(t.Context(), in)
		},
		"v2": func(c *installment.Client) (*installment.OrderData, error) {
			return c.GuaranteeLetterDataV2(t.Context(), in)
		},
	} {
		for _, body := range []string{
			`{}`, `{"extra":"x"}`, `{"header":{},"expansion":{}}`, `{"header":{"request_id":" "}}`, `{"header":null,"expansion":null}`,
			`{"expansion":{"customer":{"document":{"passport":{}}},"invoice":{},"bank":{}}}`,
		} {
			got, err := call(answering(t, http.StatusOK, body))
			require.ErrorIs(t, err, installment.ErrIncompleteResponse, "%s %s", name, body)
			assert.Nil(t, got)
		}
		for _, body := range []string{
			`{"header":{"request_id":"1"}}`, `{"expansion":{"customer":{"document":{"id_card":{"number":"1"}}}}}`,
			`{"expansion":{"invoice":{"invoice_amount":"0"}}}`, `{"expansion":{"bank":{"available_parts_count":3}}}`,
		} {
			got, err := call(answering(t, http.StatusOK, body))
			require.NoError(t, err, "%s %s", name, body)
			assert.NotNil(t, got)
		}
	}
}

// The spec signs the one document that is filled.
func TestSignedString_emptyDocuments(t *testing.T) {
	empty := installment.ClientDocuments{
		Passport:              &installment.PassportOrResidencePermitDocument{},
		ResidencePermit:       &installment.PassportOrResidencePermitDocument{},
		InternationalPassport: &installment.InternationalPassport{},
		IDCard:                &installment.IDCardDocument{},
	}
	signed := func(d installment.ClientDocuments) string {
		return (&installment.OrderData{Expansion: installment.Expansion{Customer: &installment.Customer{Document: &d}}}).SignedString()
	}
	permit, abroad, card := empty, empty, empty
	permit.ResidencePermit = &installment.PassportOrResidencePermitDocument{Series: "s", Number: "n", Issued: "i", DateOfIssue: "d"}
	abroad.InternationalPassport = &installment.InternationalPassport{Series: "s", Number: "n", DateOfIssue: "d"}
	card.IDCard = &installment.IDCardDocument{RegistryNumber: "r", Number: "n", Issued: "i", DateOfIssue: "d"}
	assert.Equal(t, "snid", signed(permit))
	assert.Equal(t, "snd", signed(abroad))
	assert.Equal(t, "rnid", signed(card))
	assert.Empty(t, signed(empty))
}

func TestAPIError_sentinelsOfTheRootPackage(t *testing.T) {
	sentinels := map[int]error{
		http.StatusUnauthorized: monobank.ErrUnauthorized, http.StatusForbidden: monobank.ErrForbidden,
		http.StatusNotFound: monobank.ErrNotFound, http.StatusTooManyRequests: monobank.ErrTooManyRequests,
	}
	for status := range sentinels {
		_, err := answering(t, status, `{"message":"x"}`).ConfirmOrder(t.Context(), "o")
		for other, sentinel := range sentinels {
			assert.Equal(t, status == other, errors.Is(err, sentinel), "%d %v", status, sentinel)
		}
	}
	_, err := answering(t, http.StatusConflict, `{}`).ConfirmOrder(t.Context(), "o")
	for _, sentinel := range sentinels {
		assert.NotErrorIs(t, err, sentinel)
	}
}
