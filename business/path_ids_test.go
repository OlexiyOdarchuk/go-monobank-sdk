package business

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathidtest"
)

func TestPathIDs_blank(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected request")
		w.WriteHeader(http.StatusBadRequest)
	})
	ctx := t.Context()
	from, to := time.Unix(1, 0), time.Unix(2, 0)
	check := func(err error, field string) {
		t.Helper()
		require.ErrorIs(t, err, ErrInvalidRequest)
		require.EqualError(t, err, "business: invalid request: "+field+" is empty or blank")
	}
	_, err := c.Statement(ctx, " ", to, from, "", 0)
	require.ErrorIs(t, err, ErrInvalidTimeRange)
	_, err = c.Statement(ctx, " ", from, to, "", StatementMaxLimit+1)
	require.EqualError(t, err, "business: invalid request: limit must be at most 500")

	for _, id := range pathidtest.Refused() {
		_, err := c.Account(ctx, id)
		check(err, "iban")
		_, err = c.AccountBalances(ctx, id, "2026-01-01", "2026-01-02")
		check(err, "iban")
		_, err = c.PaymentState(ctx, id)
		check(err, "id")
		_, err = c.Statement(ctx, id, from, to, "", 0)
		check(err, "account")
		var errs []error
		for _, err := range c.StatementAll(ctx, id, from, to, 1) {
			errs = append(errs, err)
		}
		require.Len(t, errs, 1)
		check(errs[0], "account")

		_, err = c.ContactByID(ctx, id)
		require.ErrorIs(t, err, ErrInvalidRequest)
		require.ErrorIs(t, c.DeleteContact(ctx, id), ErrInvalidRequest)
		_, err = c.SalaryRegistryStatus(ctx, id)
		require.ErrorIs(t, err, ErrInvalidRequest)
	}
}

func TestPathIDs_accepted(t *testing.T) {
	ctx := t.Context()
	from, to := time.Unix(1, 0), time.Unix(2, 0)
	for id, segment := range pathidtest.Accepted() {
		client := func(path, body string) *Client {
			var sent atomic.Int32
			t.Cleanup(func() { assert.EqualValues(t, 1, sent.Load()) })
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				sent.Add(1)
				assert.Equal(t, "/ext/v1/"+path, r.RequestURI)
				_, _ = w.Write([]byte(body))
			})
			return c
		}
		accounts := "accounts/" + segment
		_, err := client(accounts, `{"iban":"UA1","currency":980,"balance":0}`).Account(ctx, id)
		require.NoError(t, err)
		_, err = client(accounts+"/balances?dateFrom=2026-01-01&dateTo=2026-01-02", "[]").AccountBalances(ctx, id, "2026-01-01", "2026-01-02")
		require.NoError(t, err)
		_, err = client("payment/"+segment+"/state", `{"state":"DRAFT"}`).PaymentState(ctx, id)
		require.NoError(t, err)
		statement := "statement/" + segment + "/1/2"
		_, err = client(statement, "[]").Statement(ctx, id, from, to, "", 0)
		require.NoError(t, err)
		for _, err := range client("statement/"+segment+"/0/3?direction=DOWN&limit=1", "[]").StatementAll(ctx, id, from, to, 1) {
			require.NoError(t, err)
		}
	}
}
