package monobanktest_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

func TestServer_WithClientInfoWithoutBalances(t *testing.T) {
	const iban = "UA213996220000026007233566001"
	account := func(id string) bank.Account {
		return bank.Account{
			AccountID:   id,
			Currency:    currency.UAH,
			IBAN:        iban,
			Balance:     money.New(12345, currency.UAH),
			CreditLimit: money.New(50000, currency.UAH),
		}
	}
	info := &bank.ClientInfo{
		ID:       "c1",
		Name:     "Test",
		Accounts: bank.Accounts{account("acc-1"), account("acc-2")},
		Jars:     bank.Jars{{ID: "jar-1", Currency: currency.UAH, Balance: money.New(700, currency.UAH)}},
		ManagedClients: bank.ManagedClients{{
			ID: "mc-1", TIN: "1234567890", Name: "Test FOP",
			Accounts: bank.Accounts{account("fop-1")},
		}},
	}

	srv := monobanktest.NewServer(t)
	cli := personal.New("token", srv.WithClientInfoWithoutBalances(info).Option())
	got, err := cli.ClientInfo(context.Background())
	require.NoError(t, err)

	assert.Equal(t, "c1", got.ID)
	assert.Equal(t, "Test", got.Name)
	require.Len(t, got.Accounts, 2)
	require.Len(t, got.ManagedClients, 1)
	assert.Equal(t, "1234567890", got.ManagedClients[0].TIN)
	assert.Equal(t, "Test FOP", got.ManagedClients[0].Name)
	require.Len(t, got.ManagedClients[0].Accounts, 1)

	accounts := []bank.Account{got.Accounts[0], got.Accounts[1], got.ManagedClients[0].Accounts[0]}
	for i, id := range []string{"acc-1", "acc-2", "fop-1"} {
		assert.Equal(t, id, accounts[i].AccountID)
		assert.Equal(t, iban, accounts[i].IBAN, id)
		assert.Equal(t, currency.UAH, accounts[i].Currency, id)
		assert.False(t, accounts[i].HasBalance, id)
		assert.False(t, accounts[i].HasCreditLimit, id)
	}

	require.Len(t, got.Jars, 1)
	assert.Equal(t, int64(700), got.Jars[0].Balance.Minor, "jars keep their balance")
	assert.Equal(t, int64(12345), info.Accounts[0].Balance.Minor, "the fixture is not modified")

	// WithClientInfo on the same fixture sends the amounts.
	got, err = personal.New("token", srv.WithClientInfo(info).Option()).ClientInfo(context.Background())
	require.NoError(t, err)
	assert.True(t, got.Accounts[0].HasBalance)
	assert.True(t, got.Accounts[0].HasCreditLimit)
}
