package relay

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
)

// encoding/json would write such text changed, and the relay would then look
// for another account.
func TestFilter_textNotUTF8(t *testing.T) {
	const bad = "Synytsia\xca\xee\xe4"
	for want, f := range map[string]Filter{
		"accounts[1]":   {Accounts: []string{"a", bad}},
		"direction":     {Direction: bad},
		"categories[0]": {Categories: []mcc.Category{bad}},
	} {
		_, err := json.Marshal(f)
		require.ErrorIs(t, err, errBadFilter, want)
		assert.Contains(t, err.Error(), "relay: "+want+" is not valid UTF-8")
		assert.NotContains(t, err.Error(), "Synytsia")

		err = f.Validate()
		require.ErrorIs(t, err, errBadFilter, want)
		assert.NotContains(t, err.Error(), "Synytsia")
	}
	require.EqualError(t, Filter{Accounts: []string{"a", bad}}.Validate(), "relay: accounts[1] is not valid UTF-8")

	good := Filter{Accounts: []string{"\ufffd"}}
	require.NoError(t, good.Validate())
	text, err := json.Marshal(good)
	require.NoError(t, err)
	assert.Equal(t, `{"accounts":["`+"\ufffd"+`"]}`, string(text))
}
