package openbanking

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathidtest"
)

// idCall is a call with one path identifier; status is what the bank
// answers, path what it receives for the identifier "ID", query included.
type idCall struct {
	name   string
	status int
	path   string
	call   func(context.Context, *Client, string) error
}

func callErr[T any](_ T, err error) error { return err }

func idCalls() []idCall {
	acc := AccountOptions{ConsentID: "c1"}
	tx := TransactionsOptions{AccountOptions: acc, BookingStatus: BookingBooked}
	const consents, payments = "/ext/v2/consents/account-access/", "/ext/v2/payments/credit-transfers/"

	return []idCall{
		{"StartConsentAuthorisation", http.StatusCreated, consents + "ID/authorisations", func(ctx context.Context, c *Client, id string) error {
			return callErr(c.StartConsentAuthorisation(ctx, id))
		}},
		{"Consent", http.StatusOK, consents + "ID", func(ctx context.Context, c *Client, id string) error {
			return callErr(c.Consent(ctx, id))
		}},
		{"ConsentStatus", http.StatusOK, consents + "ID/status", func(ctx context.Context, c *Client, id string) error {
			return callErr(c.ConsentStatus(ctx, id))
		}},
		{"RevokeConsent", http.StatusNoContent, consents + "ID", func(ctx context.Context, c *Client, id string) error {
			return c.RevokeConsent(ctx, id)
		}},
		{"Balances", http.StatusOK, "/ext/v2/accounts/ID/balances", func(ctx context.Context, c *Client, id string) error {
			return callErr(c.Balances(ctx, id, acc))
		}},
		{"Transactions", http.StatusOK, "/ext/v2/accounts/ID/transactions?bookingStatus=booked", func(ctx context.Context, c *Client, id string) error {
			return callErr(c.Transactions(ctx, id, tx))
		}},
		{"Payment", http.StatusOK, payments + "ID", func(ctx context.Context, c *Client, id string) error {
			return callErr(c.Payment(ctx, CreditTransfers, id))
		}},
		{"PaymentStatus", http.StatusOK, payments + "ID/status", func(ctx context.Context, c *Client, id string) error {
			return callErr(c.PaymentStatus(ctx, CreditTransfers, id))
		}},
		{"CancelPayment", http.StatusNoContent, payments + "ID", func(ctx context.Context, c *Client, id string) error {
			return c.CancelPayment(ctx, CreditTransfers, id)
		}},
		{"StartPaymentAuthorisation", http.StatusCreated, payments + "ID/authorisations", func(ctx context.Context, c *Client, id string) error {
			return callErr(c.StartPaymentAuthorisation(ctx, CreditTransfers, id, AuthorisationOptions{}))
		}},
		{"PaymentAuthorisations", http.StatusOK, payments + "ID/authorisations", func(ctx context.Context, c *Client, id string) error {
			return callErr(c.PaymentAuthorisations(ctx, CreditTransfers, id))
		}},
		{"PaymentAuthorisationStatus/payment", http.StatusOK, payments + "ID/authorisations/a1", func(ctx context.Context, c *Client, id string) error {
			return callErr(c.PaymentAuthorisationStatus(ctx, CreditTransfers, id, "a1"))
		}},
		{"PaymentAuthorisationStatus/authorisation", http.StatusOK, payments + "p1/authorisations/ID", func(ctx context.Context, c *Client, id string) error {
			return callErr(c.PaymentAuthorisationStatus(ctx, CreditTransfers, "p1", id))
		}},
	}
}

// The spec requires every path identifier and gives examples. That
// whitespace counts as empty is the SDK's own rule.
func TestPathIDs_blank(t *testing.T) {
	for _, tc := range idCalls() {
		t.Run(tc.name, func(t *testing.T) {
			cli, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("unexpected request for a refused identifier: %s", r.Method)
				w.WriteHeader(http.StatusBadRequest)
			})
			for _, id := range append(blanks(), ".", "..") {
				err := tc.call(t.Context(), cli, id)
				require.ErrorIs(t, err, ErrEmptyID, "%q", id)
				require.EqualError(t, err, "openbanking: empty identifier")
			}
		})
	}
}

// One character is enough, and whitespace around it is sent as it is. The
// last three are the examples of the spec.
func TestPathIDs_sent(t *testing.T) {
	ids := pathidtest.Accepted()
	ids[" x "] = "%20x%20"
	ids["\u00a0x"] = "%C2%A0x"
	for _, id := range []string{"2409105jHHToBoHe3Lqw", "hH1eKFyoP", "241212472HToBoHe3Lq1"} {
		ids[id] = id
	}
	for _, tc := range idCalls() {
		t.Run(tc.name, func(t *testing.T) {
			body := everyRequiredField
			if tc.status == http.StatusNoContent {
				body = ""
			}
			var path atomic.Value
			reply := jsonHandler(tc.status, body)
			cli, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				path.Store(r.RequestURI)
				reply(w, r)
			})
			for id, segment := range ids {
				require.NoError(t, tc.call(t.Context(), cli, id), "%q", id)
				before, after, _ := strings.Cut(tc.path, "ID")
				assert.Equal(t, before+segment+after, path.Swap(""))
			}
		})
	}
}

// A blank identifier is reported before a payment product the spec does not
// list and before the options, like an empty one.
func TestPathIDs_checkOrder(t *testing.T) {
	c := unreachableClient(t)
	for _, id := range []string{"", " "} {
		require.ErrorIs(t, callErr(c.Payment(t.Context(), "x", id)), ErrEmptyID)
		require.ErrorIs(t, callErr(c.PaymentAuthorisationStatus(t.Context(), "x", "p1", id)), ErrEmptyID)
		require.ErrorIs(t, callErr(c.Balances(t.Context(), id, AccountOptions{})), ErrEmptyID)
		require.ErrorIs(t, callErr(c.Transactions(t.Context(), id, TransactionsOptions{})), ErrEmptyID)
	}
	require.ErrorIs(t, callErr(c.Payment(t.Context(), "x", "p1")), ErrInvalidRequest)
}
