package bank_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// The spec types managedClients[].tin as a string, but its example is
// the unquoted number 1234567890.
func TestManagedClient_tinAsStringOrNumber(t *testing.T) {
	cases := map[string]struct {
		tin  string
		want string
	}{
		"string":    {`"1234567890"`, "1234567890"},
		"number":    {`1234567890`, "1234567890"},
		"json null": {`null`, ""},
		"absent":    {``, ""},
		"leading":   {`"0123456789"`, "0123456789"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			field := ""
			if tc.tin != "" {
				field = `"tin":` + tc.tin + `,`
			}
			in := `{"clientId":"c1","accounts":[],"jars":[],"managedClients":[{"clientId":"mc-1",` + field +
				`"name":"Іван Петренко","accounts":[{"id":"fop-usd","balance":250,"creditLimit":0,"currencyCode":840,"type":"fop","iban":"UA222"}]}]}`

			var info bank.ClientInfo
			require.NoError(t, json.Unmarshal([]byte(in), &info))
			require.Len(t, info.ManagedClients, 1)
			mc := info.ManagedClients[0]
			assert.Equal(t, tc.want, mc.TIN)
			assert.Equal(t, "mc-1", mc.ID)
			assert.Equal(t, "Іван Петренко", mc.Name)
			require.Len(t, mc.Accounts, 1)
			assert.Equal(t, currency.USD, mc.Accounts[0].Balance.Code, "accounts still decode through Account")
		})
	}
}

func TestManagedClient_tinOfAnotherType(t *testing.T) {
	for _, tin := range []string{`true`, `{}`, `[1]`} {
		var mc bank.ManagedClient
		err := json.Unmarshal([]byte(`{"clientId":"mc-1","tin":`+tin+`}`), &mc)
		require.Error(t, err, tin)
		assert.Contains(t, err.Error(), "tin", tin)
	}
}
