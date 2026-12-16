package acquiring_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// In float64, 0.285*100 is 28.499999999999996; the quantity the caller
// wrote is 0.285, and half-up on that is 29.
func TestNewBasketItem_roundsDecimalQtyHalfUp(t *testing.T) {
	for _, tc := range []struct {
		qty  float64
		sum  int64
		want int64
	}{
		{0.285, 100, 29},
		{0.145, 100, 15},
		{1.005, 100, 101},
		{0.5, 1, 1},
		{1.5, 2999, 4499},
		{0.284, 100, 28},
		{0.001, 1, 0},
	} {
		it, err := acquiring.NewBasketItem("x", "c", tc.qty, tc.sum)
		require.NoError(t, err, "%v x %d", tc.qty, tc.sum)
		assert.Equal(t, tc.want, it.Total, "%v x %d", tc.qty, tc.sum)
	}
}

// The docs state no rounding rule, so a Total rounded either way is
// the caller's choice, not an error.
func TestBasketItem_Validate_acceptsEitherRounding(t *testing.T) {
	it := acquiring.BasketItem{Name: "x", Code: "c", Qty: 0.285, Sum: 100}
	for _, total := range []int64{28, 29} {
		it.Total = total
		assert.NoError(t, it.Validate(), "total %d", total)
	}
	for _, total := range []int64{27, 30} {
		it.Total = total
		assert.ErrorIs(t, it.Validate(), acquiring.ErrBasketTotal, "total %d", total)
	}

	exact := acquiring.BasketItem{Name: "x", Code: "c", Qty: 2, Sum: 2100, Total: 4201}
	assert.ErrorIs(t, exact.Validate(), acquiring.ErrBasketTotal)
}

func TestNewBasketItem_overflow(t *testing.T) {
	_, err := acquiring.NewBasketItem("x", "c", 1e10, 1e10)
	require.ErrorIs(t, err, acquiring.ErrBasketOverflow)

	it := acquiring.BasketItem{Name: "x", Code: "c", Qty: 2, Sum: math.MaxInt64, Total: -2}
	require.ErrorIs(t, it.Validate(), acquiring.ErrBasketOverflow)
}

func TestBasket_totalOverflow(t *testing.T) {
	b := acquiring.NewBasket().
		AddItem("a", "c1", 1, 1<<62).
		AddItem("b", "c2", 1, 1<<62)
	require.ErrorIs(t, b.Err(), acquiring.ErrBasketOverflow)
	assert.Equal(t, 1, b.Len())
	assert.Equal(t, int64(1<<62), b.Total())

	b = acquiring.NewBasket().
		Add(acquiring.BasketItem{Name: "a", Code: "c1", Qty: 1, Sum: 1 << 62}).
		Add(acquiring.BasketItem{Name: "b", Code: "c2", Qty: 1, Sum: 1 << 62})
	require.ErrorIs(t, b.Err(), acquiring.ErrBasketOverflow)
}
