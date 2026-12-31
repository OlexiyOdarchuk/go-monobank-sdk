package errcode

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMarks(t *testing.T) {
	ctx := t.Context()
	for name, tc := range map[string]struct {
		ctx            context.Context
		strict, marked bool
	}{
		"none":              {ctx, false, false},
		"strict":            {Strict(ctx), true, true},
		"data":              {Data(ctx), false, true},
		"data, strict":      {Strict(Data(ctx)), false, true},
		"strict, taken off": {Without(Strict(ctx)), false, false},
		"nil":               {nil, false, false},
		"nil, strict":       {Strict(nil), false, false}, //nolint:staticcheck // net/http is to refuse it
	} {
		assert.Equal(t, tc.strict, IsStrict(tc.ctx), name)
		assert.Equal(t, tc.marked, IsMarked(tc.ctx), name)
	}
	assert.Nil(t, Strict(nil)) //nolint:staticcheck // as above
	assert.Nil(t, Data(nil))   //nolint:staticcheck // as above
}

func TestRefusal(t *testing.T) {
	for body, want := range map[string][2]string{
		`{"errCode":"X"}`: {"X", "X"}, `{"errCode":"X","id":"a"}`: {"X", ""},
		`{"errCode":" ","id":"a"}`: {"", ""}, `[{"errCode":"X"}]`: {"", ""}, `{"id":"a"}`: {"", ""},
	} {
		assert.Equal(t, want, [2]string{Refusal([]byte(body), true), Refusal([]byte(body), false)}, body)
	}
}
