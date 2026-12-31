package errcode

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNamed(t *testing.T) {
	cause := errors.New("no id")
	ctx := Watch(t.Context())
	From(ctx).Keep([]byte(`{"errCode":"a\nb","other":1}`))
	assert.Same(t, From(ctx), From(Watch(ctx)), "the answer is not lost")
	err := Named(ctx, cause)
	assert.ErrorIs(t, err, cause)
	assert.Equal(t, `no id, but errCode a\nb`, err.Error())
	assert.NoError(t, Named(ctx, nil))

	From(ctx).Keep([]byte(`{"errCode":"` + strings.Repeat("ї", 600) + `"}`))
	assert.Equal(t, "no id, but errCode "+strings.Repeat("ї", 512), Named(ctx, cause).Error())
	From(ctx).Keep([]byte(`{"errCode":null}`))
	assert.Equal(t, cause, Named(ctx, cause))
	assert.Equal(t, cause, Named(t.Context(), cause))
	assert.Equal(t, cause, Named(Without(ctx), cause))
}

func TestAnswer_Refusal(t *testing.T) {
	const data = `{"errCode":"X","id":"a"}`
	for ctx, want := range map[context.Context]string{
		t.Context(): "", Watch(t.Context()): "", WithoutRequiredField(t.Context()): "X", Without(WithoutRequiredField(t.Context())): "",
	} {
		assert.Equal(t, want, From(ctx).Refusal([]byte(data)))
		assert.Equal(t, "X", From(ctx).Refusal([]byte(`{"errCode":"X"}`)))
		assert.Empty(t, From(ctx).Refusal([]byte(`{"id":"a"}`)))
	}
}

// net/http is to report a nil context.
func TestNilContext(t *testing.T) {
	var none context.Context
	assert.Nil(t, Watch(none))
	assert.Nil(t, WithoutRequiredField(none))
	assert.Nil(t, Without(none))
	assert.Nil(t, From(none))
}
