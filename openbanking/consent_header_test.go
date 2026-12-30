package openbanking

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBlankConsentHeader(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("a blank consent reached the server")
		w.WriteHeader(http.StatusBadRequest)
	})
	for _, id := range append(blanks(), "") {
		a := AccountOptions{ConsentID: id}
		_, err := c.Accounts(t.Context(), AccountsOptions{AccountOptions: a})
		require.ErrorIs(t, err, ErrMissingConsentID)
		_, err = c.Balances(t.Context(), "a", a)
		require.ErrorIs(t, err, ErrMissingConsentID)
		_, err = c.Transactions(t.Context(), "a", TransactionsOptions{AccountOptions: a, BookingStatus: BookingBooked})
		require.ErrorIs(t, err, ErrMissingConsentID)
	}
	_, err := c.Transactions(t.Context(), " ", TransactionsOptions{})
	require.ErrorIs(t, err, ErrEmptyID)
	_, err = c.Transactions(t.Context(), "a", TransactionsOptions{AccountOptions: AccountOptions{ConsentID: " "}})
	require.ErrorIs(t, err, ErrMissingConsentID)
}

func TestBankPaymentIDIsForwarded(t *testing.T) {
	id := strings.Repeat("p", 71)
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ext/v2/payments/credit-transfers/"+id {
			t.Error("payment id changed")
		}
		jsonHandler(http.StatusOK, everyRequiredField)(w, r)
	})
	_, err := c.Payment(t.Context(), CreditTransfers, id)
	require.NoError(t, err)
}
