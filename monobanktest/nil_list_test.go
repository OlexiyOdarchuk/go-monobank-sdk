package monobanktest_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// A nil fixture is an empty list on the wire, not null, which the clients
// refuse.
func TestNilListsAreEmpty(t *testing.T) {
	srv := monobanktest.NewServer(t).WithStatement("a", nil).WithRates(nil)

	txs, err := personal.New("test", srv.Option()).Transactions(t.Context(), "a", time.Unix(1, 0), time.Unix(2, 0))
	require.NoError(t, err)
	assert.Empty(t, txs)

	rates, err := bank.New(srv.Option()).Rates(t.Context())
	require.NoError(t, err)
	assert.Empty(t, rates)
}
