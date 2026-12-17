package corporate

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestErrNilRequestText(t *testing.T) {
	assert.EqualError(t, ErrNilRequest, "corporate: request body is nil")
	assert.True(t, errors.Is(fmt.Errorf("wrapped: %w", ErrNilRequest), ErrNilRequest))
	assert.EqualError(t, ErrEmptyAuthMaker, "corporate: authMaker is nil")
}
