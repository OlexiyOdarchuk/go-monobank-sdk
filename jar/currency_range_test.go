package jar_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ByLongID needs the currency, so one that is no code of ISO 4217 (1 to 999)
// is an error. ByShortID goes on without it, as with any it cannot read.
func TestCurrencyRange(t *testing.T) {
	for code, want := range map[string]int{"1": 1, "999": 999, "0": 0, "1000": 0, "-1": 0} {
		info, err := clientFor(t, `{"jarId":"a","amount":1,"currency":`+code+`}`).ByLongID(t.Context(), "abc123")
		if want == 0 {
			require.ErrorContains(t, err, "currency", code)
			assert.Nil(t, info, code)
		} else {
			require.NoError(t, err, code)
			assert.Equal(t, want, info.Currency, code)
		}
		for _, sent := range []string{code, `"` + code + `"`} {
			short, err := clientFor(t, `{"extJarId":"a","jarAmount":1,"currency":`+sent+`}`).ByShortID(t.Context(), "abc123")
			require.NoError(t, err, sent)
			assert.Equal(t, want, short.Currency, sent)
		}
	}
}
