package notsent_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
)

type typedError struct{ n int }

func (typedError) Error() string { return "typed" }

func TestMark(t *testing.T) {
	cause := fmt.Errorf("outer: %w", typedError{7})
	err := notsent.Mark(cause, "refused")

	assert.Equal(t, cause.Error(), err.Error(), "the text does not change")
	require.ErrorIs(t, err, cause)
	var typed typedError
	require.ErrorAs(t, err, &typed)
	assert.Equal(t, 7, typed.n)

	for name, e := range map[string]error{
		"itself":  err,
		"wrapped": fmt.Errorf("a: %w", fmt.Errorf("b: %w", err)),
		"joined":  errors.Join(errors.New("x"), err),
	} {
		why, ok := notsent.Reason(e)
		assert.True(t, ok, name)
		assert.Equal(t, "refused", why, name)
	}
}

func TestReason_withoutMark(t *testing.T) {
	for _, err := range []error{nil, errors.New("x"), fmt.Errorf("a: %w", errors.New("refused"))} {
		why, ok := notsent.Reason(err)
		assert.False(t, ok)
		assert.Empty(t, why)
	}
	assert.NoError(t, notsent.Mark(nil, "refused"))
}

// The error of a request that was sent can hold the mark of another one.
func TestUnmark(t *testing.T) {
	inner := notsent.Mark(typedError{7}, "refused")
	err := notsent.Unmark(fmt.Errorf("transport: %w", inner))

	_, ok := notsent.Reason(fmt.Errorf("a: %w", err))
	assert.False(t, ok)
	assert.Equal(t, "transport: typed", err.Error())
	require.ErrorIs(t, err, typedError{7})

	plain := errors.New("x")
	assert.Same(t, plain, notsent.Unmark(plain), "an error without a mark is left as it is")
	assert.NoError(t, notsent.Unmark(nil))
}
