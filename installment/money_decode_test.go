package installment_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

func TestMoney_UnmarshalJSON_accepts(t *testing.T) {
	cases := []struct {
		raw  string
		want int64 // kopecks
	}{
		{`0`, 0},
		{`-0`, 0},
		{`-0.00`, 0},
		{`"-0"`, 0},
		{`0.01`, 1},
		{`-0.01`, -1},
		{`0.28`, 28},
		{`0.29`, 29},
		{`1.01`, 101},
		{`-1.01`, -101},
		{`1.5`, 150},
		{`"00.05"`, 5},
		{`  2499.99  `, 249999},
		{`"2499.99"`, 249999},

		// Zeros after the second decimal lose nothing.
		{`1.500`, 150},
		{`-1.500`, -150},
		{`2499.990000`, 249999},
		{`"0.000"`, 0},
		{`1.` + strings.Repeat("0", 4096), 100},

		// The ends of int64.
		{`92233720368547758.07`, math.MaxInt64},
		{`"92233720368547758.07"`, math.MaxInt64},
		{`92233720368547758.0700`, math.MaxInt64},
		{`92233720368547758`, math.MaxInt64 - 7},
		{`-92233720368547758.07`, -math.MaxInt64},
		{`-92233720368547758.08`, math.MinInt64},
		{`"-92233720368547758.08"`, math.MinInt64},

		// Exponent form (RFC 8259, section 6), with the point moved exactly.
		{`1e3`, 100000},
		{`1E+3`, 100000},
		{`"1e3"`, 100000},
		{`1.25e2`, 12500},
		{`1.25E7`, 1250000000},
		{`1.0E7`, 1000000000},
		{`1e-2`, 1},
		{`-1e-2`, -1},
		{`1000e-3`, 100},
		{`1.005e1`, 1005},
		{`1.500e0`, 150},
		{`1e0003`, 100000},
		{`1e16`, 1000000000000000000},
		{`0.00000001e8`, 100},
		{`9.223372036854775807e16`, math.MaxInt64},
		{`-9.223372036854775808e16`, math.MinInt64},
		{`0e400`, 0},
		{`-0.0e-400`, 0},
		{`0e-99999999999999999999`, 0},
		{`1` + strings.Repeat("0", 4096) + `e-4096`, 100},

		// Zeros before the first digit add nothing.
		{`"0000000000000000000000001"`, 100},

		// No amount.
		{`null`, 0},
	}
	for _, c := range cases {
		t.Run(shortName(c.raw), func(t *testing.T) {
			m := installment.MoneyFromKopecks(777)
			require.NoError(t, m.UnmarshalJSON([]byte(c.raw)))
			assert.Equal(t, c.want, m.Kopecks)
		})
	}
}

func TestMoney_UnmarshalJSON_rejects(t *testing.T) {
	cases := []string{
		// Characters that are not digits, in every position.
		`1.00x`, `"1.00x"`, `1.001abc`, `"1.001abc"`, `"1.0x"`, `"1.x"`, `"x.00"`, `"1x.00"`,
		`"1,50"`, `"1.2.3"`, `"1 000.00"`, `"1_000"`, `" 1.00"`, `"1.00 "`, `"١.٥"`,
		// Signs.
		`-+5`, `"-+5"`, `"+5"`, `"+-5"`, `"--5"`, `"1.-5"`, `"1.+5"`, `"1.5-"`, `"-"`, `"- 1"`,
		// A digit is required on both sides of the point.
		`1.`, `"1."`, `".5"`, `"-.5"`, `"."`,
		// Exponent form that is no number, not whole kopecks or outside int64.
		`1e`, `1e+`, `"1e-"`, `"e5"`, `"-e5"`, `1e1.5`, `"1e 3"`, `1e--2`, `1.e2`, `"1e3e3"`, `"1e3x"`, `"1e٣"`,
		`1e-3`, `1.005e0`, `1e-400`, `1e-99999999999999999999`,
		`1e17`, `1e400`, `1e99999999999999999999`, `9.223372036854775808e16`, `-9.223372036854775809e16`,
		// Fractions of a kopeck.
		`0.001`, `-0.001`, `0.285`, `-0.285`, `1.005`, `-1.005`, `"1.005"`, `0.999`, `1.0049`,
		`0.30000000000000004`, `1.` + strings.Repeat("0", 4096) + `1`, `92233720368547758.079`,
		// Outside int64.
		`92233720368547758.08`, `"92233720368547758.08"`, `-92233720368547758.09`,
		`92233720368547759`, `99999999999999999`, `-99999999999999999`,
		`9223372036854775807`, `-9223372036854775808`, `18446744073709551616`,
		strings.Repeat("9", 4096), `"-` + strings.Repeat("9", 4096) + `.99"`,
		// Not an amount at all.
		`"NaN"`, `"Infinity"`, `"-Inf"`, `"null"`, `""`, `" "`, `true`, `{}`, `[]`, `"1.00`, `"`,
	}
	for _, raw := range cases {
		t.Run(shortName(raw), func(t *testing.T) {
			m := installment.MoneyFromKopecks(777)
			err := m.UnmarshalJSON([]byte(raw))
			require.ErrorIsf(t, err, installment.ErrInvalidMoney, "decoded as %d kopecks", m.Kopecks)
			assert.Equal(t, int64(777), m.Kopecks, "a failed decode must not change the value")
			assert.Contains(t, []string{
				"installment: invalid money value: not a decimal number",
				"installment: invalid money value: more than 2 decimal places",
				"installment: invalid money value: out of range",
			}, err.Error(), "the error must not repeat the input")
		})
	}
}

func TestMoney_UnmarshalJSON_reason(t *testing.T) {
	for raw, want := range map[string]string{
		`1e--2`: "not a decimal number", `1e++2`: "not a decimal number", `1e`: "not a decimal number",
		`1e-3`: "more than 2 decimal places", `1e-99999999999999999999`: "more than 2 decimal places",
		`1e17`: "out of range", `1e99999999999999999999`: "out of range", `1e+99999999999999999999`: "out of range",
	} {
		var m installment.Money
		require.EqualError(t, m.UnmarshalJSON([]byte(raw)), "installment: invalid money value: "+want, raw)
	}
}

// Every endpoint that returns an amount must surface the decode error. The
// guarantee letter keeps the text of such an amount instead.
func TestMoney_malformedAmountFailsTheCall(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		body string
		call func(*installment.Client) error
	}{
		{"OrderData total_sum", `{"total_sum":1.25e-2}`, func(c *installment.Client) error {
			return errOf(c.OrderData(ctx, "o"))
		}},
		{"OrderInfo reverse sum", `{"reverse_list":[{"sum":"1.-5"}]}`, func(c *installment.Client) error {
			return errOf(c.OrderInfo(ctx, "o"))
		}},
		{"DailyReport commission", `{"orders":[{"order_id":"o","total_sum":100,"transferred_sum":1,"commission":62.49975}]}`, func(c *installment.Client) error {
			return errOf(c.DailyReport(ctx, "2026-05-13"))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cli, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(c.body))
			})
			err := c.call(cli)
			require.ErrorIs(t, err, installment.ErrInvalidMoney)
			require.ErrorIs(t, err, installment.ErrIncompleteResponse)
		})
	}
}

func TestMoney_insideStructReportsInvalidMoney(t *testing.T) {
	var p installment.Product
	err := json.Unmarshal([]byte(`{"name":"x","count":1,"sum":1.005}`), &p)
	require.ErrorIs(t, err, installment.ErrInvalidMoney)
}

func shortName(s string) string {
	if len(s) > 48 {
		return s[:48] + "..."
	}

	return s
}
