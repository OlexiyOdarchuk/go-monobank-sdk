package corporate

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

func TestGetSettings_optionalOfAnotherType(t *testing.T) {
	got, err := answering(t, `{"id":"k","name":5,"logo":{},"webhook":[],"canRename":"yes","phone":380,"email":"a@b",
		"permissionRequest":{"id":7,"status":"review"},"renameRequest":"x"}`).GetSettings(t.Context())
	require.NoError(t, err)
	assert.Equal(t, &Settings{ID: "k", Email: "a@b", PermissionRequest: &PermissionRequestView{Status: PermissionRequestReview}}, got)

	_, err = answering(t, `{"id":{}}`).GetSettings(t.Context())
	require.ErrorContains(t, err, `field "id"`)
}

func TestClientInfo_optionalOfAnotherType(t *testing.T) {
	info, err := answering(t, `{"permissions":"s","clientId":5,"name":true,"accounts":[{"id":"a","iban":7,"balance":"5","creditLimit":3,"currencyCode":"UAH"}]}`).
		ClientInfo(t.Context(), "rq-1")
	require.NoError(t, err)
	assert.Empty(t, info.ID)
	require.Len(t, info.Accounts, 1)
	a := info.Accounts[0]
	assert.Equal(t, currency.UAH, a.Currency)
	assert.False(t, a.HasBalance)
	assert.True(t, a.HasCreditLimit)

	for _, body := range []string{
		`{"permissions":5}`, `{"permissions":"s","accounts":"x"}`, `{"permissions":"s","accounts":[5]}`,
		`{"permissions":"s","accounts":[{"id":5}]}`, `{"permissions":"s","jars":{}}`, `{"permissions":"s","managedClients":true}`,
	} {
		_, err := answering(t, body).ClientInfo(t.Context(), "rq-1")
		assert.Error(t, err, body)
	}
}

func TestSignatureStatus_optionalOfAnotherType(t *testing.T) {
	got, err := answering(t, `{"requestId":"rq-1","documents":[{"status":"signed","name":5,"hash":"ab","signers":[{"name":"A","post":{},"tin":12,"edrpou":14360570},{"date":5}]},{"status":"pending","signers":null}]}`).
		SignatureStatus(t.Context(), "rq-1")
	require.NoError(t, err)
	assert.Equal(t, []Document{
		{Status: DocSigned, Hash: "ab", Signers: []Signer{{Name: "A", TIN: "12", EDRPOU: "14360570"}, {}}},
		{Status: DocPending},
	}, got.Documents)

	for _, body := range []string{
		`{"requestId":"rq-1","documents":[{"status":5}]}`, `{"requestId":5}`, `{"requestId":"rq-1","documents":{}}`, `{"requestId":"rq-1","documents":[7]}`,
		// Who signed must not get lost.
		`{"requestId":"rq-1","documents":[{"status":"signed","signers":"x"}]}`,
		`{"requestId":"rq-1","documents":[{"status":"signed","signers":["x"]}]}`,
		`{"requestId":"rq-1","documents":[{"status":"signed","signers":[{"tin":true}]}]}`,
		`{"requestId":"rq-1","documents":[{"status":"signed","signers":[{"edrpou":{}}]}]}`,
	} {
		_, err := answering(t, body).SignatureStatus(t.Context(), "rq-1")
		assert.Error(t, err, body)
	}
}

func TestRevokeGrant_expiresAtOfAnotherType(t *testing.T) {
	got, err := answering(t, `{"requestId":"rq-1","expiresAt":1767225600}`).RevokeGrant(t.Context(), "rq-1")
	require.NoError(t, err)
	assert.Equal(t, &GrantRevokeResponse{RequestID: "rq-1"}, got)
}

// The time in the path is Unix time, and an account has no rows of 1970.
func TestTransactions_unsetFrom(t *testing.T) {
	c := newTestClient(t, nil)
	for _, to := range []time.Time{{}, time.Unix(1_700_000_000, 0)} {
		for _, from := range []time.Time{{}, time.Unix(-1, 0), time.Unix(0, 0), time.Unix(0, 999_999_999)} {
			check := func(err error) {
				require.ErrorIs(t, err, bank.ErrInvalidTimeRange)
				require.ErrorContains(t, err, "1970-01-01")
			}
			_, err := c.Transactions(t.Context(), "rq-1", "0", from, to)
			check(err)
			_, err = c.TransactionsRange(t.Context(), "rq-1", "0", from, to)
			check(err)
			for _, err := range c.TransactionsRangeIter(t.Context(), "rq-1", "0", from, to) {
				check(err)
			}
		}
	}
}

func TestTransactions_unreadableRow(t *testing.T) {
	c := answering(t, `[{"id":"a","time":1700000002,"amount":1},{"id":"b","time":1700000001,"amount":"x"},{"id":"c","time":1700000000,"amount":2,"hold":"no"}]`)
	from := time.Unix(1_700_000_000, 0)
	txs, err := c.Transactions(t.Context(), "rq-1", "0", from, from.Add(time.Hour))
	require.ErrorIs(t, err, bank.ErrStatementRowsUnreadable)
	assert.Len(t, txs, 2)
	txs, err = c.TransactionsRange(t.Context(), "rq-1", "0", from, from.Add(time.Hour))
	require.ErrorIs(t, err, bank.ErrStatementRowsUnreadable)
	assert.Len(t, txs, 2)
}
