package ccy_test

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/ccy"
)

func TestValid(t *testing.T) {
	for c := currency.Code(-1100); c <= 1100; c++ {
		assert.Equal(t, c >= 1 && c <= 999, ccy.Valid(c), int(c))
	}
	for _, c := range []currency.Code{math.MinInt32, math.MaxInt32, 65536 + 980} {
		assert.False(t, ccy.Valid(c), int(c))
	}
}

func TestDecode(t *testing.T) {
	const none = -1 // an error
	for in, want := range map[string]struct{ number, text int }{
		`0`: {0, 0}, `1`: {1, 1}, `980`: {980, 980}, `999`: {999, 999}, `null`: {7, 7},
		`-1`: {none, none}, `-980`: {none, none}, `1000`: {none, none}, `4294968276`: {none, none},
		`9.5`: {none, none}, `1e400`: {none, none}, `true`: {none, none}, `[]`: {none, none},
		`"980"`: {none, 980}, `"008"`: {none, 8}, `"UAH"`: {none, 980}, `"000"`: {none, none}, `"0"`: {none, none},
		`"1000"`: {none, none}, `"-1"`: {none, none}, `"+980"`: {none, none}, `""`: {none, none}, `" "`: {none, none}, `"MARK"`: {none, none},
	} {
		number, text, digits := ccy.Code(7), ccy.CodeOrText(7), ccy.CodeOrDigits(7)
		ofDigits := want.text
		if in == `"UAH"` {
			ofDigits = none
		}
		for got, tc := range map[json.Unmarshaler]struct {
			value func() int
			want  int
		}{
			&number: {func() int { return int(number) }, want.number},
			&text:   {func() int { return int(text) }, want.text},
			&digits: {func() int { return int(digits) }, ofDigits},
		} {
			err := json.Unmarshal([]byte(in), got)
			if tc.want != none {
				require.NoError(t, err, "%T %s", got, in)
				assert.Equal(t, tc.want, tc.value(), "%T %s", got, in)

				continue
			}
			require.Error(t, err, "%T %s", got, in)
			assert.Equal(t, 7, tc.value(), "%T %s", got, in)
			assert.NotContains(t, err.Error(), "MARK")
		}
	}
}

func TestOutside(t *testing.T) {
	for in, want := range map[string]struct{ number, text bool }{
		`-1`: {true, true}, `1000`: {true, true}, `4294968276`: {true, true}, `99999999999999999999`: {true, true}, `-99999999999999999999`: {true, true},
		`0`: {}, `-0`: {}, `1`: {}, `999`: {}, `null`: {}, ``: {}, `98.5`: {}, `1e400`: {}, `1e3`: {}, `true`: {}, `{}`: {}, `[]`: {},
		`"1000"`: {false, true}, `"-1"`: {false, true}, `"000"`: {}, `"980"`: {}, `"UAH"`: {}, `""`: {}, `"1000 "`: {},
	} {
		assert.Equal(t, want.number, ccy.Outside(json.RawMessage(in)), in)
		assert.Equal(t, want.text, ccy.OutsideOrText(json.RawMessage(in)), in)
	}
}
