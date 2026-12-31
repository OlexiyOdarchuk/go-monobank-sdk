package business

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// The published spec gives counterEdrpou the type string and the example
// 21133352, a number, and currencyCode the type string and the example
// "980".
func TestStatement_numberInAStringField(t *testing.T) {
	for _, tc := range []struct {
		name, fields, edrpou, code string
		want                       currency.Code
	}{
		{"both numbers", `"counterEdrpou":21133352,"currencyCode":980`, "21133352", "980", currency.UAH},
		{"both strings", `"counterEdrpou":"21133352","currencyCode":"980"`, "21133352", "980", currency.UAH},
		{"alpha-3", `"counterEdrpou":"00032112","currencyCode":"UAH"`, "00032112", "UAH", currency.UAH},
		{"null", `"counterEdrpou":null,"currencyCode":null`, "", "", 0},
		{"absent", `"status":"DONE"`, "", "", 0},
		{"unknown currency", `"currencyCode":1`, "", "1", 1},
		{"last code", `"currencyCode":"999"`, "", "999", 999},
		{"above the codes", `"currencyCode":1000`, "", "1000", 0},
		{"zero", `"currencyCode":"000"`, "", "000", 0},
		{"not a currency", `"currencyCode":-1`, "", "-1", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := clientAnswering(t, `[{"id":"a","time":1719472805,"amount":-100,`+tc.fields+`}]`)
			items, err := c.Statement(t.Context(), "UA293220010000026000000000001", time.Unix(1719472800, 0), time.Time{}, "", 0)
			require.NoError(t, err)
			require.Len(t, items, 1)
			assert.Equal(t, tc.edrpou, items[0].CounterEdrpou)
			assert.Equal(t, tc.code, items[0].CurrencyCode)
			assert.Equal(t, tc.want, items[0].Amount.Code)
			assert.Equal(t, int64(-100), items[0].Amount.Minor)
		})
	}
	for _, field := range []string{"counterEdrpou", "currencyCode"} {
		for _, v := range []string{`true`, `{}`, `["MARK"]`} {
			var it StatementItem
			assert.Error(t, json.Unmarshal([]byte(`{"amount":1,"`+field+`":`+v+`}`), &it), "%s %s", field, v)
		}
	}
}

// answerCall is a call and how its answer is read.
type answerCall struct {
	name string
	do   func(ctx context.Context, c *Client) (got bool, err error)
}

var (
	accountsCall = answerCall{"Accounts", func(ctx context.Context, c *Client) (bool, error) {
		out, err := c.Accounts(ctx)
		return out != nil, err
	}}
	accountCall = answerCall{"Account", func(ctx context.Context, c *Client) (bool, error) {
		out, err := c.Account(ctx, "UA293220010000026000000000001")
		return out != nil, err
	}}
	balancesCall = answerCall{"AccountBalances", func(ctx context.Context, c *Client) (bool, error) {
		out, err := c.AccountBalances(ctx, "UA293220010000026000000000001", "2026-01-01", "2026-01-31")
		return out != nil, err
	}}
	statementCall = answerCall{"Statement", func(ctx context.Context, c *Client) (bool, error) {
		out, err := c.Statement(ctx, "UA293220010000026000000000001", time.Unix(1, 0), time.Time{}, "", 0)
		return out != nil, err
	}}
	operationCall = answerCall{"Operation", func(ctx context.Context, c *Client) (bool, error) {
		out, err := c.Operation(ctx, "op-1", "")
		return out != nil, err
	}}
	contactCall = answerCall{"ContactByID", func(ctx context.Context, c *Client) (bool, error) {
		out, err := c.ContactByID(ctx, testContactID)
		return out != nil, err
	}}
	searchCall = answerCall{"SearchSalaryRegistryRecipients", func(ctx context.Context, c *Client) (bool, error) {
		out, err := c.SearchSalaryRegistryRecipients(ctx,
			&SearchSalaryRegistryRecipientRequest{RegistryReference: "r", INN: "3096889974"})
		return out != nil, err
	}}
	uploadCall = answerCall{"UploadPayslips", func(ctx context.Context, c *Client) (bool, error) {
		out, err := c.UploadPayslips(ctx, &BatchPayslipRequest{Period: "2026-01", Employees: BatchEmployees{{
			Identification: "3262002039",
			Attributes:     BatchAttributes{{AttributeName: "a", Value: "1"}},
		}}})
		return out != nil, err
	}}
	sendCall = answerCall{"SendPayslipsToMobile", func(ctx context.Context, c *Client) (bool, error) {
		out, err := c.SendPayslipsToMobile(ctx, "2026-01")
		return out != nil, err
	}}
	importCall = answerCall{"ImportStatus", func(ctx context.Context, c *Client) (bool, error) {
		out, err := c.ImportStatus(ctx, "2026-01")
		return out != nil, err
	}}
)

// A field the answer is asked for that is missing, null or blank is an
// error that names the field and matches ErrEmptyResponse.
func TestAnswerWithoutAField(t *testing.T) {
	const ok = `{"iban":"UA-MARK","currency":980,"balance":1.5}`
	for _, tc := range []struct {
		call        answerCall
		body, field string
	}{
		{accountsCall, `[` + ok + `,{"iban":"UA-MARK","currency":980}]`, "balance in row 2"},
		{accountsCall, `[{"iban":"UA-MARK","currency":980,"balance":null}]`, "balance in row 1"},
		{accountsCall, `[{"currency":980,"balance":1}]`, "iban in row 1"},
		{accountsCall, `[{}]`, "iban in row 1"},
		{accountsCall, `[null]`, "iban in row 1"},
		{accountsCall, `[` + ok + `,{"iban":"UA-MARK","balance":1}]`, "currency in row 2"},
		{accountsCall, `[{"iban":"UA-MARK","currency":null,"balance":1}]`, "currency in row 1"},
		{accountsCall, `[{"iban":"UA-MARK","currency":0,"balance":1}]`, "currency in row 1"},
		{accountCall, `{"iban":"UA-MARK","currency":0,"balance":1}`, "currency"},
		{accountCall, `{"iban":"UA-MARK","balance":1}`, "currency"},
		{accountCall, `{"iban":"UA-MARK","currency":null,"balance":1}`, "currency"},
		{accountCall, `{}`, "iban"},
		{accountCall, `null`, "iban"},
		{accountCall, `{"iban":" ","balance":1}`, "iban"},
		{accountCall, `{"iban":"UA-MARK","currency":980}`, "balance"},
		{accountCall, `{"iban":"UA-MARK","currency":980,"balance":null}`, "balance"},
		{balancesCall, `[{"date":"2026-01-01","balance":0},{"date":"2026-01-02"}]`, "balance in row 2"},
		{balancesCall, `[{"date":"2026-01-01","balance":null,"isFinal":true}]`, "balance in row 1"},
		{statementCall, `[{"id":"MARK","time":5,"amount":0},{"id":"MARK","time":6}]`, "amount in row 2"},
		{statementCall, `[{"id":"MARK","time":5,"amount":null}]`, "amount in row 1"},
		{statementCall, `[null]`, "amount in row 1"},
		{operationCall, `{}`, "id"},
		{operationCall, `null`, "id"},
		{operationCall, `{"id":"\t","amount":1}`, "id"},
		{operationCall, `{"id":"MARK","time":5}`, "amount"},
		{operationCall, `{"id":"MARK","time":5,"amount":null}`, "amount"},
		{contactCall, `{}`, "id"},
		{contactCall, `null`, "id"},
		{contactCall, `{"id":" ","fullName":"MARK"}`, "id"},
		{searchCall, `{}`, "registryState"},
		{searchCall, `null`, "registryState"},
		{searchCall, `{"registryState":" ","recipients":[]}`, "registryState"},
		{importCall, `{}`, "result"},
		{importCall, `null`, "result"},
		{importCall, `{"result":null}`, "result"},
		{importCall, `{"period":"2026-01","status":"LOADED"}`, "result"},
		{importCall, `{"result":{}}`, "result.status"},
		{importCall, `{"result":{"status":""}}`, "result.status"},
		{importCall, `{"result":{"status":"LOADED","totalSuccessEmployees":1,"totalFailedEmployees":0}}`, "result.totalEmployees"},
		{importCall, `{"result":{"status":"LOADED","totalEmployees":1,"totalFailedEmployees":0}}`, "result.totalSuccessEmployees"},
		{importCall, `{"result":{"status":"LOADED","totalEmployees":1,"totalSuccessEmployees":1,"totalFailedEmployees":null}}`, "result.totalFailedEmployees"},
	} {
		t.Run(tc.call.name+"/"+tc.body, func(t *testing.T) {
			got, err := tc.call.do(t.Context(), clientAnswering(t, tc.body))
			require.ErrorIs(t, err, monobank.ErrEmptyResponse)
			assert.NotErrorIs(t, err, ErrOutcomeUnknown, "a read")
			assert.False(t, monobank.MayHaveBeenDone(err))
			switch {
			case tc.body == "null" && tc.call.name != "ImportStatus":
				assert.ErrorContains(t, err, "the answer is null")
			case tc.body == "[null]":
				assert.EqualError(t, err, "business: row 1: null, not an object")
			default:
				assert.EqualError(t, err, "business: the response has no "+tc.field)
			}
			_, only := errors.AsType[*monobank.RowError](err)
			assert.Equal(t, strings.Contains(tc.field, " in row "), only)
			assert.Equal(t, only, got, "a result comes only with the error of a row")
		})
	}
}

// What is not needed to use the answer stays optional, a value the spec
// does not list still decodes and so does a field it does not name.
func TestAnswerThatIsEnough(t *testing.T) {
	for _, tc := range []struct {
		call answerCall
		body string
	}{
		{accountsCall, `[]`},
		{accountsCall, `[{"iban":"UA1","currency":980,"balance":0,"new":{"a":1}}]`},
		{accountCall, `{"iban":"UA1","currency":980,"balance":-0.0,"new":null}`},
		{accountCall, `{"iban":"UA1","currency":980,"balance":"42.50"}`},
		{balancesCall, `[]`},
		{balancesCall, `[{"date":"2026-01-01","balance":0,"isFinal":null}]`},
		{balancesCall, `[{"date":"2026-01-01","balance":"-1.25"}]`},
		{statementCall, `[]`},
		{statementCall, `[{"amount":0,"status":"NEW_STATUS","new":1}]`},
		{operationCall, `{"id":"a","time":null,"amount":0,"status":"NEW_STATUS"}`},
		{contactCall, `{"id":"a","documentType":"NEW_TYPE"}`},
		{searchCall, `{"registryState":"NEW_STATE","recipients":[]}`},
		{importCall, `{"result":{"status":"NEW","totalEmployees":0,"totalSuccessEmployees":0,"totalFailedEmployees":0,"failedEmployees":null}}`},
		{uploadCall, `{"result":{"status":"NEW","batchStats":{"employeesInBatch":0,"successInBatch":0,"failedInBatch":0},` +
			`"overallStats":{"totalEmployees":0,"totalSuccessEmployees":0,"totalFailedEmployees":0},"failedEmployees":null}}`},
		{sendCall, `{"result":{"status":"NEW","employeesSent":0,"new":[]}}`},
	} {
		t.Run(tc.call.name+"/"+tc.body, func(t *testing.T) {
			got, err := tc.call.do(t.Context(), clientAnswering(t, tc.body))
			require.NoError(t, err)
			assert.True(t, got)
		})
	}
}

func TestAccount_balanceAsAString(t *testing.T) {
	acc, err := clientAnswering(t, `{"iban":"UA1","currency":980,"balance":"42.50"}`).Account(t.Context(), "UA293220010000026000000000001")
	require.NoError(t, err)
	assert.Equal(t, Account{IBAN: "UA1", Currency: 980, Balance: 42.5}, *acc)

	points, err := clientAnswering(t, `[{"date":"2026-01-02","balance":"-1.25","isFinal":true}]`).
		AccountBalances(t.Context(), "UA293220010000026000000000001", "2026-01-01", "2026-01-31")
	require.NoError(t, err)
	assert.Equal(t, []BalancePoint{{Date: "2026-01-02", Balance: -1.25, IsFinal: true}}, points)

	// Not JSON numbers, though strconv reads some of them.
	for _, v := range []string{`""`, `"null"`, `"NaN"`, `"Inf"`, `"0x1p4"`, `"1,5"`, `"MARK"`, `true`, `{}`, `"\"1\""`} {
		_, err := clientAnswering(t, `{"iban":"UA1","currency":980,"balance":`+v+`}`).Account(t.Context(), "UA293220010000026000000000001")
		require.Error(t, err, v)
		assert.NotContains(t, err.Error(), "MARK")
	}
}

// The two payslip writes have no idempotency key. An answer that cannot be
// read says that the outcome is unknown, and where to look before a repeat.
func TestPayslipWrite_unreadableAnswer(t *testing.T) {
	const (
		batch   = `"batchStats":{"employeesInBatch":2,"successInBatch":1,"failedInBatch":1}`
		overall = `"overallStats":{"totalEmployees":2,"totalSuccessEmployees":1,"totalFailedEmployees":1}`
	)
	for _, tc := range []struct {
		call        answerCall
		body, field string // field is "" for an answer that is not JSON of the right shape
	}{
		{uploadCall, `{}`, "result"},
		{uploadCall, `null`, "result"},
		{uploadCall, `{"result":null}`, "result"},
		{uploadCall, `{"result":{}}`, "result.status"},
		{uploadCall, `{"status":"LOADED"}`, "result"},
		{uploadCall, `{"result":{` + batch + `,` + overall + `}}`, "result.status"},
		{uploadCall, `{"result":{"status":"LOADED",` + overall + `}}`, "result.batchStats"},
		{uploadCall, `{"result":{"status":"LOADED",` + batch + `}}`, "result.overallStats"},
		{uploadCall, `{"result":{"status":"LOADED","batchStats":null,` + overall + `}}`, "result.batchStats"},
		{uploadCall, `{"result":{"status":"LOADED",` + batch[:len(batch)-1] + `,"employeesInBatch":null},` + overall + `}}`, "result.batchStats.employeesInBatch"},
		{uploadCall, strings.Replace(`{"result":{"status":"LOADED",`+batch+`,`+overall+`}}`, `"successInBatch":1,`, "", 1), "result.batchStats.successInBatch"},
		{uploadCall, strings.Replace(`{"result":{"status":"LOADED",`+batch+`,`+overall+`}}`, `,"failedInBatch":1`, "", 1), "result.batchStats.failedInBatch"},
		{uploadCall, strings.Replace(`{"result":{"status":"LOADED",`+batch+`,`+overall+`}}`, `"totalEmployees":2,`, "", 1), "result.overallStats.totalEmployees"},
		{uploadCall, strings.Replace(`{"result":{"status":"LOADED",`+batch+`,`+overall+`}}`, `"totalSuccessEmployees":1,`, "", 1), "result.overallStats.totalSuccessEmployees"},
		{uploadCall, strings.Replace(`{"result":{"status":"LOADED",`+batch+`,`+overall+`}}`, `,"totalFailedEmployees":1`, "", 1), "result.overallStats.totalFailedEmployees"},
		{uploadCall, ``, ""},
		{uploadCall, `{"result":["MARK"]}`, ""},
		{uploadCall, `{"result":{"status":"MARK`, ""},
		{sendCall, `{}`, "result"},
		{sendCall, `{"result":null}`, "result"},
		{sendCall, `{"result":{}}`, "result.status"},
		{sendCall, `{"result":{"status":"SENT"}}`, "result.employeesSent"},
		{sendCall, `{"result":{"employeesSent":3}}`, "result.status"},
		{sendCall, ``, ""},
		{sendCall, `"MARK"`, ""},
	} {
		t.Run(tc.call.name+"/"+tc.body, func(t *testing.T) {
			calls := 0
			c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls++
				_, _ = w.Write([]byte(tc.body))
			})
			got, err := tc.call.do(t.Context(), c)
			require.ErrorIs(t, err, ErrOutcomeUnknown)
			assert.True(t, monobank.MayHaveBeenDone(err))
			assert.False(t, got)
			assert.Equal(t, 1, calls, "sent once")
			assert.Contains(t, err.Error(), "the outcome is unknown")
			assert.Contains(t, err.Error(), "do not just repeat")
			assert.Contains(t, err.Error(), "ImportStatus")
			assert.NotContains(t, err.Error(), "MARK")
			if tc.field != "" || tc.body == "" {
				require.ErrorIs(t, err, monobank.ErrEmptyResponse)
			}
			if tc.field != "" {
				assert.True(t, strings.HasSuffix(err.Error(), "the response has no "+tc.field), err.Error())
			}
		})
	}
	// A refusal is not an unknown outcome.
	for _, call := range []answerCall{uploadCall, sendCall} {
		c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) })
		_, err := call.do(t.Context(), c)
		var apiErr *monobank.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.NotErrorIs(t, err, ErrOutcomeUnknown)
	}
}

// A 200 says that the bank took the request, also when its body cannot be
// read to the end.
func TestPayslipWrite_bodyNotReadToTheEnd(t *testing.T) {
	t.Parallel()
	broken := map[string]struct {
		handler http.HandlerFunc
		opts    []monobank.Option
		want    error
	}{
		"truncated": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "500")
			_, _ = w.Write([]byte(`{"result":`))
		}, nil, io.ErrUnexpectedEOF},
		"deadline in the body": {func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"result":`))
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		}, nil, context.DeadlineExceeded},
		"deadline before the body": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		}, nil, context.DeadlineExceeded},
		"too large": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"result":{"status":"MARK"}}`))
		}, []monobank.Option{monobank.WithMaxResponseSize(10)}, monobank.ErrResponseTooLarge},
	}
	noAnswer := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// Read, so that the server notices the client going away.
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	})
	for _, call := range []answerCall{uploadCall, sendCall} {
		do := func(t *testing.T, h http.HandlerFunc, wait time.Duration, opts ...monobank.Option) error {
			var calls atomic.Int32
			_, srv := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				h(w, r)
			})
			c := New("test-token", append(opts, monobank.WithBaseURL(srv.URL))...)
			ctx, cancel := context.WithTimeout(t.Context(), wait)
			defer cancel()
			got, err := call.do(ctx, c)
			assert.False(t, got)
			assert.Equal(t, int32(1), calls.Load(), "sent once")

			return err
		}
		for name, tc := range broken {
			t.Run(call.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				wait := time.Minute
				if errors.Is(tc.want, context.DeadlineExceeded) {
					wait = 300 * time.Millisecond
				}
				err := do(t, tc.handler, wait, tc.opts...)
				require.ErrorIs(t, err, ErrOutcomeUnknown)
				assert.True(t, monobank.MayHaveBeenDone(err))
				require.ErrorIs(t, err, tc.want)
				assert.Contains(t, err.Error(), "read ImportStatus first")
				assert.NotContains(t, err.Error(), "MARK")
			})
		}
		// Without a 200 the error stays as it is.
		t.Run(call.name+"/no answer", func(t *testing.T) {
			t.Parallel()
			err := do(t, noAnswer, 300*time.Millisecond)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.NotErrorIs(t, err, ErrOutcomeUnknown)
		})
	}
}

func TestPayslipAnswers_fields(t *testing.T) {
	up, err := clientAnswering(t, `{"result":{"period":"2026-01","status":"LOADED",`+
		`"batchStats":{"employeesInBatch":6,"successInBatch":4,"failedInBatch":2},`+
		`"overallStats":{"totalEmployees":15,"totalSuccessEmployees":10,"totalFailedEmployees":5},`+
		`"failedEmployees":[{"identification":"1234567890","reason":"CONTACT_NOT_FOUND"}],`+
		`"createdAt":"2026-01-15T10:30:00Z","updatedAt":"2026-01-15T10:35:00Z"}}`).
		UploadPayslips(t.Context(), &BatchPayslipRequest{Period: "2026-01", Employees: BatchEmployees{{
			Identification: "3262002039", Attributes: BatchAttributes{{AttributeName: "a", Value: "1"}},
		}}})
	require.NoError(t, err)
	assert.Equal(t, BatchPayslipResponse{
		Period: "2026-01", Status: "LOADED",
		BatchStats:      BatchStats{EmployeesInBatch: 6, SuccessInBatch: 4, FailedInBatch: 2},
		OverallStats:    OverallStats{TotalEmployees: 15, TotalSuccessEmployees: 10, TotalFailedEmployees: 5},
		FailedEmployees: FailedEmployees{{Identification: "1234567890", Reason: ContactNotFound}},
		CreatedAt:       "2026-01-15T10:30:00Z", UpdatedAt: "2026-01-15T10:35:00Z",
	}, *up)

	st, err := clientAnswering(t, `{"result":{"period":"2026-01","status":"SENT","totalEmployees":15,`+
		`"totalSuccessEmployees":10,"totalFailedEmployees":5,"createdAt":"a","updatedAt":"b"}}`).
		ImportStatus(t.Context(), "2026-01")
	require.NoError(t, err)
	assert.Equal(t, ImportStatusResponse{Period: "2026-01", Status: ImportSent, TotalEmployees: 15,
		TotalSuccessEmployees: 10, TotalFailedEmployees: 5, CreatedAt: "a", UpdatedAt: "b"}, *st)

	sent, err := clientAnswering(t, `{"result":{"period":"2026-01","status":"SENT","employeesSent":7}}`).
		SendPayslipsToMobile(t.Context(), "2026-01")
	require.NoError(t, err)
	assert.Equal(t, SendResult{Period: "2026-01", Status: "SENT", EmployeesSent: 7}, *sent)
}
