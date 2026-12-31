package bank

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A report and the reason of an unparsed answer name the field with a number
// that is no currency code, whichever type has it.
func TestModels_currencyOutOfRange(t *testing.T) {
	models := undocumented().Models
	for body, tc := range map[string]struct {
		model reflect.Type
		path  string
	}{
		`{"accounts":[{"id":"a","currencyCode":%s}]}`:         {reflect.TypeFor[ClientInfo](), "accounts[].currencyCode"},
		`{"jars":[{"id":"a","currencyCode":%s}]}`:             {reflect.TypeFor[ClientInfo](), "jars[].currencyCode"},
		`[{"id":"a","currencyCode":%s}]`:                      {reflect.TypeFor[Transactions](), "[].currencyCode"},
		`[{"currencyCodeA":%s,"currencyCodeB":980}]`:          {reflect.TypeFor[Rates](), "[].currencyCodeA"},
		`[{"currencyCodeA":840,"currencyCodeB":%s,"date":1}]`: {reflect.TypeFor[Rates](), "[].currencyCodeB"},
	} {
		for _, code := range []string{"-1", "1000"} {
			m, ok := models.Mismatch(fmt.Appendf(nil, body, code), tc.model)
			require.True(t, ok, body)
			assert.Equal(t, tc.path+": expected an integer, got an integer out of range", m.Text())
		}
		_, ok := models.Mismatch(fmt.Appendf(nil, body, "999"), tc.model)
		assert.False(t, ok, body)
	}
}
