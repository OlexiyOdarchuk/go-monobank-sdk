package rowerr

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

var errRow = errors.New("p: ")

func rows(t *testing.T, body string) error {
	t.Helper()
	var l List[struct {
		ID int `json:"id"`
	}]
	require.NoError(t, json.Unmarshal([]byte(body), &l))
	for _, lost := range l.Lost {
		assert.NotEmpty(t, lost.Raw)
	}

	return New("list", l.Lost, "p: ", func(l Lost) error { return fmt.Errorf("%wrow %d: %w", errRow, l.Index, l.Err) })
}

func isRow(err error) bool {
	_, ok := errors.AsType[*monobank.RowError](err)

	return ok
}

func TestNew_text(t *testing.T) {
	require.NoError(t, rows(t, `[{"id":1}]`))
	require.EqualError(t, rows(t, `[{"id":1},7]`), "p: row 1: not an object")
	require.EqualError(t, rows(t, `[7,8,{},9]`), "p: row 0: not an object; row 1: not an object; row 3: not an object")
	err := rows(t, `[7,7,7,7,7]`)
	require.EqualError(t, err, "p: row 0: not an object; row 1: not an object; row 2: not an object; and 2 more")
	assert.Len(t, Of(err), 5, "all are there, named or not")
	assert.Nil(t, Of(fmt.Errorf("wrapped: %w", err)))
}

func TestList_notAnArray(t *testing.T) {
	var l List[struct{}]
	require.NoError(t, json.Unmarshal([]byte(`null`), &l))
	assert.Nil(t, l.Rows)
	require.NoError(t, json.Unmarshal([]byte(`[]`), &l))
	assert.NotNil(t, l.Rows)
	require.Error(t, json.Unmarshal([]byte(`{}`), &l))
}

// An error that ends a list is told from one of rows also when both happened.
func TestEnd(t *testing.T) {
	lost, other := rows(t, `[7]`), errors.New("cut")
	require.NoError(t, End(nil, nil))
	assert.True(t, isRow(End(lost, nil)))
	assert.Equal(t, other, End(nil, other))
	err := End(lost, other)
	assert.False(t, isRow(err))
	require.ErrorIs(t, err, other)
	require.ErrorIs(t, err, errRow)
	assert.Nil(t, Of(err))
	require.EqualError(t, err, "cut; before that: p: row 0: not an object")
}

func TestRowError_withoutAnError(t *testing.T) {
	assert.EqualError(t, &monobank.RowError{Index: 2}, "monobank: row 3 of the list cannot be read")
}
