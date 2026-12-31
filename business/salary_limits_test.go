package business_test

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
)

// The expected values below are from the published corp-api spec:
//
//	SalaryRecipientModel               amount, integer int64, minimum 1, maximum 10000000000
//	SalaryRegistryBatchRecipientModel  amount, integer int64, minimum 1, maximum 10000000000
//	BatchPayslipRequest                employees, array, minItems 1, maxItems 1000
//
// CreateSalaryRegistryRequest.recipients is the v1 list and has no minItems or
// maxItems; SubmitSalaryRegistryBatchRequest.recipients is 1..1000, which
// [business.ErrBatchSize] already covers.

// recorder is a fake corp-api server that answers every request with the
// body of the path and keeps the bodies it received.
type recorder struct {
	mu     sync.Mutex
	bodies [][]byte
}

func (r *recorder) sent() [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([][]byte(nil), r.bodies...)
}

func newRecorder(t *testing.T) (*business.Client, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		rec.mu.Lock()
		rec.bodies = append(rec.bodies, b)
		rec.mu.Unlock()
		switch req.URL.Path {
		case "/ext/v1/payslips/batch":
			_, _ = w.Write([]byte(`{"result":{"period":"2026-01","status":"LOADED",` +
				`"batchStats":{"employeesInBatch":1,"successInBatch":1,"failedInBatch":0},` +
				`"overallStats":{"totalEmployees":1,"totalSuccessEmployees":1,"totalFailedEmployees":0}}}`))
		case "/ext/v2/payments/salary/registries":
			_, _ = w.Write([]byte(`{"id":"r-1","registryReference":"ref-1","state":"API_LOADING"}`))
		case "/ext/v1/payslip-imports/status":
			_, _ = w.Write([]byte(`{"result":{"status":"LOADED",` +
				`"totalEmployees":1,"totalSuccessEmployees":1,"totalFailedEmployees":0}}`))
		case "/ext/v1/payslip-imports/send":
			_, _ = w.Write([]byte(`{"result":{"status":"SENT","employeesSent":1}}`))
		case "/ext/v1/payslips/pdf":
			_, _ = w.Write([]byte("%PDF-1.7"))
		default:
			_, _ = w.Write([]byte(`{"id":"r-1","state":"SAVED"}`))
		}
	}))
	t.Cleanup(srv.Close)
	c := business.New("test-token", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
	t.Cleanup(func() { _ = c.Close() })

	return c, rec
}

func salaryRecipient(amount int64) business.SalaryRecipient {
	return business.SalaryRecipient{
		FullName: "Петренко Петро Петрович",
		INN:      "3096889974",
		IBAN:     "UA213223130000026007233566001",
		Amount:   amount,
	}
}

// salaryRegistry and salaryBatch are complete requests with the examples of
// the spec.
func salaryRegistry(rs ...business.SalaryRecipient) business.CreateSalaryRegistryRequest {
	return business.CreateSalaryRegistryRequest{
		RegistryName: "Заробітна плата за серпень 2025", SenderIBAN: "UA293220010000026000000000001",
		SalaryRegistryType: "salary", From: "2025-08-01", To: "2025-08-31", Recipients: rs,
	}
}

func salaryBatch(rs ...business.SalaryRecipient) business.SubmitSalaryRegistryBatchRequest {
	return business.SubmitSalaryRegistryBatchRequest{
		RegistryReference: "salary-2026-09-001", SenderIBAN: "UA293220010000026000000000001",
		SalaryRegistryType: "salary", From: "2026-09-01", To: "2026-09-30", Recipients: rs,
	}
}

// salaryOp is one of the two registry calls that carry recipients.
type salaryOp struct {
	name string
	// do sends recipients and returns the JSON the SDK should have sent.
	do func(t *testing.T, c *business.Client, rs business.SalaryRecipients) ([]byte, error)
}

func salaryOps() []salaryOp {
	return []salaryOp{
		{"v1 CreateSalaryRegistry", func(t *testing.T, c *business.Client, rs business.SalaryRecipients) ([]byte, error) {
			in := business.CreateSalaryRegistryRequest{
				RegistryName: "Заробітна плата", SenderIBAN: "UA293220010000026000000000001",
				SalaryRegistryType: "salary", From: "2026-09-01", To: "2026-09-30", Recipients: rs,
			}
			want, err := json.Marshal(in)
			require.NoError(t, err)
			_, err = c.CreateSalaryRegistry(t.Context(), uuidLower, &in)

			return want, err
		}},
		{"v2 SubmitSalaryRegistryBatch", func(t *testing.T, c *business.Client, rs business.SalaryRecipients) ([]byte, error) {
			in := business.SubmitSalaryRegistryBatchRequest{
				RegistryReference: "salary-2026-09-001", SenderIBAN: "UA293220010000026000000000001",
				SalaryRegistryType: "salary", From: "2026-09-01", To: "2026-09-30", Recipients: rs,
			}
			want, err := json.Marshal(in)
			require.NoError(t, err)
			_, err = c.SubmitSalaryRegistryBatch(t.Context(), uuidLower, &in)

			return want, err
		}},
	}
}

// salaryRefusal sends rs and returns the error, after checking that it is the
// sentinel, not an API error, and that nothing reached the server.
func salaryRefusal(t *testing.T, op salaryOp, rs business.SalaryRecipients) error {
	t.Helper()
	c, rec := newRecorder(t)
	_, err := op.do(t, c, rs)
	require.ErrorIs(t, err, business.ErrInvalidRequest)
	var apiErr *monobank.APIError
	assert.NotErrorAs(t, err, &apiErr)
	assert.Empty(t, rec.sent(), "a refused request is not sent")

	return err
}

func assertSalaryRefused(t *testing.T, op salaryOp, rs business.SalaryRecipients, wantIn string) {
	t.Helper()
	err := salaryRefusal(t, op, rs)
	assert.Contains(t, err.Error(), wantIn)
}

func assertSalarySent(t *testing.T, op salaryOp, rs business.SalaryRecipients) {
	t.Helper()
	c, rec := newRecorder(t)
	want, err := op.do(t, c, rs)
	require.NoError(t, err)
	sent := rec.sent()
	require.Len(t, sent, 1)
	assert.JSONEq(t, string(want), string(sent[0]))
}

func TestSalaryRecipientAmount_limits(t *testing.T) {
	for _, op := range salaryOps() {
		t.Run(op.name, func(t *testing.T) {
			for _, amount := range []int64{math.MinInt64, -1, 0, 10_000_000_001, math.MaxInt64} {
				t.Run("refused "+strconv.FormatInt(amount, 10), func(t *testing.T) {
					assertSalaryRefused(t, op, business.SalaryRecipients{salaryRecipient(amount)},
						"recipient 1: amount must be 1 to 10000000000 minor units")
				})
			}
			for _, amount := range []int64{1, 2, 10_000_000_000 - 1, 10_000_000_000} {
				t.Run("sent "+strconv.FormatInt(amount, 10), func(t *testing.T) {
					assertSalarySent(t, op, business.SalaryRecipients{salaryRecipient(amount)})
				})
			}
		})
	}
}

// The error says which recipient, counting from 1, and a bad row anywhere in
// the list stops the whole request.
func TestSalaryRecipientAmount_namesTheRecipient(t *testing.T) {
	for _, op := range salaryOps() {
		t.Run(op.name, func(t *testing.T) {
			for _, bad := range []int{1, 2, 3, 500, 1000} {
				t.Run("bad row "+strconv.Itoa(bad), func(t *testing.T) {
					rs := make(business.SalaryRecipients, 1000)
					for i := range rs {
						rs[i] = salaryRecipient(100)
					}
					rs[bad-1].Amount = 0
					assertSalaryRefused(t, op, rs, fmt.Sprintf("recipient %d: amount ", bad))
				})
			}
			t.Run("the first bad row is named", func(t *testing.T) {
				rs := business.SalaryRecipients{salaryRecipient(100), salaryRecipient(0), salaryRecipient(-5)}
				assertSalaryRefused(t, op, rs, "recipient 2: amount ")
			})
			t.Run("rows at both limits are sent", func(t *testing.T) {
				rs := business.SalaryRecipients{salaryRecipient(1), salaryRecipient(10_000_000_000), salaryRecipient(100)}
				assertSalarySent(t, op, rs)
			})
		})
	}
}

// The request is refused for the missing idempotency key before its amounts
// are looked at, so the caller learns about the key first.
func TestSalaryRegistry_keyIsCheckedBeforeAmounts(t *testing.T) {
	recipients := business.SalaryRecipients{salaryRecipient(0)}
	calls := map[string]func(c *business.Client) error{
		"v1 CreateSalaryRegistry": func(c *business.Client) error {
			_, err := c.CreateSalaryRegistry(t.Context(), "",
				&business.CreateSalaryRegistryRequest{Recipients: recipients})

			return err
		},
		"v2 SubmitSalaryRegistryBatch": func(c *business.Client) error {
			_, err := c.SubmitSalaryRegistryBatch(t.Context(), "",
				&business.SubmitSalaryRegistryBatchRequest{Recipients: recipients})

			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			c, rec := newRecorder(t)
			err := call(c)
			require.ErrorIs(t, err, business.ErrIdempotencyKeyRequired)
			assert.NotErrorIs(t, err, business.ErrInvalidRequest)
			assert.Empty(t, rec.sent())
		})
	}
}

// The v2 count rule is older than this check and keeps its own error, and it
// is applied before the amounts.
func TestSubmitSalaryRegistryBatch_countKeepsItsError(t *testing.T) {
	op := salaryOps()[1]
	c, rec := newRecorder(t)
	_, err := op.do(t, c, nil)
	require.ErrorIs(t, err, business.ErrBatchSize)
	assert.NotErrorIs(t, err, business.ErrInvalidRequest)

	rs := make(business.SalaryRecipients, business.MaxSalaryBatchRecipients+1)
	for i := range rs {
		rs[i] = salaryRecipient(0)
	}
	_, err = op.do(t, c, rs)
	require.ErrorIs(t, err, business.ErrBatchSize)
	assert.Empty(t, rec.sent())
}

// The message names the field and never a value of the request: not the
// amount, not a name, a tax id, an IBAN or a purpose.
func TestSalaryRecipientAmount_errorHasNoValue(t *testing.T) {
	for _, op := range salaryOps() {
		t.Run(op.name, func(t *testing.T) {
			// Not 0: its digit is in the limits the message states.
			for _, amount := range []int64{-987654321, 10_000_000_001, 12345678901} {
				r := salaryRecipient(amount)
				r.AdditionalPurpose = " за жовтень 2026"
				r.DocumentNumber = "АБ654321"
				err := salaryRefusal(t, op, business.SalaryRecipients{salaryRecipient(100), r})
				assert.Contains(t, err.Error(), "recipient 2: amount ")
				for _, secret := range []string{
					strconv.FormatInt(amount, 10), "987654321", "10000000001", "12345678901",
					r.FullName, "Петренко", r.INN, r.IBAN, r.AdditionalPurpose, "жовтень", r.DocumentNumber,
				} {
					assert.NotContains(t, err.Error(), secret)
				}
			}
		})
	}
}

func payslipRequest(n int) business.BatchPayslipRequest {
	employees := make(business.BatchEmployees, n)
	for i := range employees {
		employees[i] = business.BatchEmployee{
			Identification: "3262002039",
			Attributes:     business.BatchAttributes{{AttributeName: "Базова зарплата", Value: "50000", SortOrder: 1}},
		}
	}
	return business.BatchPayslipRequest{Period: "2026-01", Employees: employees}
}

func TestUploadPayslips_employeeCount(t *testing.T) {
	for _, n := range []int{0, 1001, 1002, 5000} {
		t.Run("refused "+strconv.Itoa(n), func(t *testing.T) {
			c, rec := newRecorder(t)
			in := payslipRequest(n)
			_, err := c.UploadPayslips(t.Context(), &in)
			require.ErrorIs(t, err, business.ErrInvalidRequest)
			assert.Contains(t, err.Error(), "employees must be 1 to 1000")
			var apiErr *monobank.APIError
			assert.NotErrorAs(t, err, &apiErr)
			assert.Empty(t, rec.sent(), "a refused request is not sent")
		})
	}
	for _, n := range []int{1, 2, 999, 1000} {
		t.Run("sent "+strconv.Itoa(n), func(t *testing.T) {
			c, rec := newRecorder(t)
			in := payslipRequest(n)
			want, err := json.Marshal(in)
			require.NoError(t, err)
			_, err = c.UploadPayslips(t.Context(), &in)
			require.NoError(t, err)
			sent := rec.sent()
			require.Len(t, sent, 1)
			assert.JSONEq(t, string(want), string(sent[0]))
		})
	}
	t.Run("nil list is the same as empty", func(t *testing.T) {
		c, rec := newRecorder(t)
		_, err := c.UploadPayslips(t.Context(), &business.BatchPayslipRequest{Period: "2026-01"})
		require.ErrorIs(t, err, business.ErrInvalidRequest)
		assert.Empty(t, rec.sent())
	})
	t.Run("nil request keeps its error", func(t *testing.T) {
		c, rec := newRecorder(t)
		_, err := c.UploadPayslips(t.Context(), nil)
		require.ErrorIs(t, err, business.ErrNilRequest)
		assert.Empty(t, rec.sent())
	})
}

// Neither the number of employees nor an identification (a tax id or a
// passport number) is in the message.
func TestUploadPayslips_errorHasNoValue(t *testing.T) {
	c, _ := newRecorder(t)
	in := payslipRequest(1001)
	in.Employees[0].Identification = "AB123456"
	_, err := c.UploadPayslips(t.Context(), &in)
	require.ErrorIs(t, err, business.ErrInvalidRequest)
	for _, secret := range []string{"1001", "3262002039", "AB123456", "50000", "Базова"} {
		assert.NotContains(t, err.Error(), secret)
	}
}
