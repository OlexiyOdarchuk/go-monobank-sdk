package noretry

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

type otherKey struct{}

func TestIs(t *testing.T) {
	ctx := context.Background()
	assert.False(t, Is(ctx), "unmarked context")

	marked := With(ctx)
	assert.True(t, Is(marked))
	assert.False(t, Is(ctx), "With must not change its argument")

	// A context derived from a marked one, as a caller's middleware or
	// a timeout would make, keeps the mark.
	derived := context.WithValue(marked, otherKey{}, "x")
	assert.True(t, Is(derived))
}
