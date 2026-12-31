package business

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- salary contacts: missing endpoints ---

func TestSearchContacts(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/ext/v1/salary-contacts/search", r.URL.Path)
		assert.Equal(t, "Петренко", r.URL.Query().Get("query"))
		assert.Equal(t, "20", r.URL.Query().Get("limit"))
		_, _ = w.Write([]byte(`{"hasMore":false,"contacts":[{"id":"c1","fullName":"Петренко П."}]}`))
	})

	out, err := c.SearchContacts(context.Background(), "Петренко", 20, 0)
	require.NoError(t, err)
	assert.False(t, out.HasMore)
	require.Len(t, out.Contacts, 1)
	assert.Equal(t, "Петренко П.", out.Contacts[0].FullName)
}

// Contact ids in the format the spec gives them (format uuid); the contacts
// calls refuse any other.
const (
	testContactID  = "123e4567-e89b-12d3-a456-426614174000"
	testContactID2 = "223e4567-e89b-12d3-a456-426614174000"
)

// An Idempotency-Key and a registry id in the format the spec gives them
// (format uuid); the salary registry calls refuse any other.
const (
	testSalaryKey  = "323e4567-e89b-12d3-a456-426614174000"
	testSalaryKey2 = "423e4567-e89b-12d3-a456-426614174000"
	testRegistryID = "523e4567-e89b-12d3-a456-426614174000"
)

func TestContactByID(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/ext/v1/salary-contacts/"+testContactID, r.URL.Path)
		_, _ = w.Write([]byte(`{"id":"` + testContactID + `","fullName":"X","iban":"UA1","documentType":"ID_CARD"}`))
	})

	out, err := c.ContactByID(context.Background(), testContactID)
	require.NoError(t, err)
	assert.Equal(t, testContactID, out.ID)
	assert.Equal(t, IDCard, out.DocumentType)
}

func TestDeleteContact(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/ext/v1/salary-contacts/"+testContactID, r.URL.Path)
		_, _ = w.Write([]byte(`{}`))
	})

	require.NoError(t, c.DeleteContact(context.Background(), testContactID))
}

// --- accounts: single by IBAN ---

func TestAccount_single(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/ext/v1/accounts/UA293220010000026000000000001", r.URL.Path)
		_, _ = w.Write([]byte(`{"iban":"UA293220010000026000000000001","currency":980,"balance":1000.50}`))
	})

	out, err := c.Account(context.Background(), "UA293220010000026000000000001")
	require.NoError(t, err)
	assert.Equal(t, "UA293220010000026000000000001", out.IBAN)
	assert.InDelta(t, 1000.50, out.Balance, 1e-9)
}

// --- salary registries: 2 of 3 untested endpoints ---

func TestCreateSalaryRegistry_setsIdempotencyKey(t *testing.T) {
	var seenKey string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		seenKey = r.Header.Get("Idempotency-Key")
		body, _ := io.ReadAll(r.Body)
		var got CreateSalaryRegistryRequest
		require.NoError(t, json.Unmarshal(body, &got))
		assert.Equal(t, "August 2026", got.RegistryName)
		require.Len(t, got.Recipients, 1)
		assert.Equal(t, int64(50000), got.Recipients[0].Amount)
		_, _ = w.Write([]byte(`{"id":"reg-1","state":"SAVED","createTimestamp":"2026-08-15T10:30:00Z"}`))
	})

	out, err := c.CreateSalaryRegistry(context.Background(), testSalaryKey,
		&CreateSalaryRegistryRequest{
			RegistryName:       "August 2026",
			SenderIBAN:         "UA293220010000026000000000001",
			SalaryRegistryType: "SALARY",
			From:               "2026-08-01",
			To:                 "2026-08-31",
			Recipients: []SalaryRecipient{
				{FullName: "Петренко П.", INN: "3096889974", IBAN: "UA213223130000026007233566001", Amount: 50000},
			},
		})
	require.NoError(t, err)
	assert.Equal(t, testSalaryKey, seenKey)
	assert.Equal(t, "reg-1", out.ID)
}

func TestCreateSalaryRegistry_nil(t *testing.T) {
	c := New("x")
	_, err := c.CreateSalaryRegistry(context.Background(), "k", nil)
	assert.ErrorIs(t, err, ErrNilRequest)
}

func TestSalaryRegistryStatus(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/ext/v1/payments/salary/registries/"+testRegistryID+"/status", r.URL.Path)
		_, _ = w.Write([]byte(`{"status":"FAIL","updatedAt":"2026-08-15T11:45:00Z","declineReason":"insufficient funds"}`))
	})

	out, err := c.SalaryRegistryStatus(context.Background(), testRegistryID)
	require.NoError(t, err)
	assert.Equal(t, RegistryFail, out.Status)
	assert.Equal(t, "insufficient funds", out.DeclineReason)
}

// --- salary registries: batch upload (v2) ---

func TestSubmitSalaryRegistryBatch(t *testing.T) {
	var seenKey string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/ext/v2/payments/salary/registries", r.URL.Path)
		seenKey = r.Header.Get("Idempotency-Key")
		body, _ := io.ReadAll(r.Body)
		var got map[string]any
		require.NoError(t, json.Unmarshal(body, &got))
		assert.Equal(t, "salary-2026-09-acme-001", got["registryReference"])
		assert.NotContains(t, got, "registryName", "unset name must be omitted")
		recipients := got["recipients"].([]any)
		require.Len(t, recipients, 1)
		assert.NotContains(t, recipients[0], "fullName", "fullName is optional in a batch")
		_, _ = w.Write([]byte(`{"id":"123e4567-e89b-12d3-a456-426614174000",` +
			`"registryReference":"salary-2026-09-acme-001","state":"API_LOADING",` +
			`"createTimestamp":"2026-09-15T10:30:00Z"}`))
	})

	out, err := c.SubmitSalaryRegistryBatch(context.Background(), testSalaryKey2,
		&SubmitSalaryRegistryBatchRequest{
			RegistryReference:  "salary-2026-09-acme-001",
			SenderIBAN:         "UA293220010000026000000000001",
			SalaryRegistryType: "salary",
			From:               "2026-09-01",
			To:                 "2026-09-30",
			Recipients:         SalaryRecipients{{INN: "2962300713", IBAN: "UA213223130000026007233566001", Amount: 50000}},
		})
	require.NoError(t, err)
	assert.Equal(t, testSalaryKey2, seenKey)
	assert.Equal(t, "salary-2026-09-acme-001", out.RegistryReference)
	assert.Equal(t, RegistryAPILoading, out.State)
}

func TestSubmitSalaryRegistryBatch_rejectsBeforeSending(t *testing.T) {
	c := New("x")
	ctx := context.Background()
	full := &SubmitSalaryRegistryBatchRequest{
		Recipients: make(SalaryRecipients, MaxSalaryBatchRecipients+1),
	}

	_, err := c.SubmitSalaryRegistryBatch(ctx, "k", nil)
	assert.ErrorIs(t, err, ErrNilRequest)
	_, err = c.SubmitSalaryRegistryBatch(ctx, "", &SubmitSalaryRegistryBatchRequest{})
	assert.ErrorIs(t, err, ErrIdempotencyKeyRequired)
	_, err = c.SubmitSalaryRegistryBatch(ctx, testSalaryKey, &SubmitSalaryRegistryBatchRequest{})
	assert.ErrorIs(t, err, ErrBatchSize)
	_, err = c.SubmitSalaryRegistryBatch(ctx, testSalaryKey, full)
	assert.ErrorIs(t, err, ErrBatchSize)
}

func TestFinalizeSalaryRegistry(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/ext/v2/payments/salary/registries/finalize", r.URL.Path)
		body, _ := io.ReadAll(r.Body)
		assert.JSONEq(t, `{"registryReference":"salary-2026-09-acme-001"}`, string(body))
		w.WriteHeader(http.StatusOK)
	})

	require.NoError(t, c.FinalizeSalaryRegistry(context.Background(), "salary-2026-09-acme-001"))
	assert.ErrorIs(t, c.FinalizeSalaryRegistry(context.Background(), ""), ErrEmptyRegistryReference)
}

// --- statement: single operation lookup ---

func TestOperation(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/ext/v1/statement", r.URL.Path)
		assert.Equal(t, "op-1", r.URL.Query().Get("id"))
		assert.Equal(t, "ext-42", r.URL.Query().Get("externalReference"))
		_, _ = w.Write([]byte(`{"id":"op-1","externalReference":"ext-42","amount":-12345,"status":"DONE","currencyCode":"UAH"}`))
	})

	out, err := c.Operation(context.Background(), "op-1", "ext-42")
	require.NoError(t, err)
	assert.Equal(t, "op-1", out.ID)
	assert.Equal(t, OperationDone, out.Status)
	assert.Equal(t, int64(-12345), out.Amount.Minor)
}

func TestOperation_sendsOnlyTheGivenRef(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		assert.Equal(t, "ext-42", q.Get("externalReference"))
		assert.False(t, q.Has("id"), "empty id must not be sent")
		_, _ = w.Write([]byte(`{"id":"op-1","externalReference":"ext-42","amount":-100,"status":"DONE"}`))
	})

	out, err := c.Operation(context.Background(), "", "ext-42")
	require.NoError(t, err)
	assert.Equal(t, "op-1", out.ID)

	_, err = c.Operation(context.Background(), "", "")
	assert.ErrorIs(t, err, ErrOperationRefRequired)
}

// --- payments: single PaymentState by id ---

func TestPaymentState_byID(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/ext/v1/payment/pmt-7/state", r.URL.Path)
		_, _ = w.Write([]byte(`{"id":"pmt-7","state":"DRAFT"}`))
	})

	out, err := c.PaymentState(context.Background(), "pmt-7")
	require.NoError(t, err)
	assert.Equal(t, PaymentDraft, out.State)
}

// --- payslips: 4 missing endpoints ---

func TestDeletePayslips(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/ext/v1/payslips/batch", r.URL.Path)
		body, _ := io.ReadAll(r.Body)
		var got DeletePayslipsRequest
		require.NoError(t, json.Unmarshal(body, &got))
		assert.Equal(t, "2026-01", got.Period)
		assert.Equal(t, []string{"1234567890", "0987654321"}, got.Identifications)
		_, _ = w.Write([]byte(`{}`))
	})

	require.NoError(t, c.DeletePayslips(context.Background(), &DeletePayslipsRequest{
		Period:          "2026-01",
		Identifications: []string{"1234567890", "0987654321"},
	}))
}

func TestImportStatus_unwrapsResult(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/ext/v1/payslip-imports/status", r.URL.Path)
		assert.Equal(t, "2026-01", r.URL.Query().Get("period"))
		_, _ = w.Write([]byte(`{"result":{"period":"2026-01","status":"LOADED","totalEmployees":10,"totalSuccessEmployees":9,"totalFailedEmployees":1,"failedEmployees":[{"identification":"X","reason":"CONTACT_NOT_FOUND"}],"createdAt":"a","updatedAt":"b"}}`))
	})

	out, err := c.ImportStatus(context.Background(), "2026-01")
	require.NoError(t, err)
	assert.Equal(t, ImportLoaded, out.Status)
	assert.Equal(t, 10, out.TotalEmployees)
	require.Len(t, out.FailedEmployees, 1)
	assert.Equal(t, ContactNotFound, out.FailedEmployees[0].Reason)
}

func TestDeleteImport(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/ext/v1/payslip-imports", r.URL.Path)
		assert.Equal(t, "2026-01", r.URL.Query().Get("period"))
		_, _ = w.Write([]byte(`{}`))
	})

	require.NoError(t, c.DeleteImport(context.Background(), "2026-01"))
}

func TestSendPayslipsToMobile_unwrapsResult(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/ext/v1/payslip-imports/send", r.URL.Path)
		assert.Equal(t, "2026-01", r.URL.Query().Get("period"))
		_, _ = w.Write([]byte(`{"result":{"period":"2026-01","status":"SENT","employeesSent":42}}`))
	})

	out, err := c.SendPayslipsToMobile(context.Background(), "2026-01")
	require.NoError(t, err)
	assert.Equal(t, "SENT", out.Status)
	assert.Equal(t, 42, out.EmployeesSent)
}
