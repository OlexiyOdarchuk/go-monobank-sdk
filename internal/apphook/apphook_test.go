package apphook

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReport(t *testing.T) {
	Report(nil, errors.New("x"))
	Report(func(error) { t.Error("called without an error") }, nil)
	var got error
	Report(func(err error) { got = err; panic("in OnError") }, errors.New("x"))
	require.EqualError(t, got, "x")
}

func TestServe(t *testing.T) {
	var got []error
	report := func(err error) { got = append(got, err) }
	Serve(report, "pkg", func() {})
	assert.Empty(t, got)

	assert.PanicsWithValue(t, "SECRET", func() { Serve(report, "pkg", func() { panic("SECRET") }) }, "it goes on")
	require.Len(t, got, 1)
	assert.Equal(t, "pkg: a function of the application panicked", got[0].Error(), "without the value")

	assert.PanicsWithValue(t, "first", func() {
		Serve(func(error) { panic("second") }, "pkg", func() { panic("first") })
	}, "a panic of the report does not replace it")
	assert.PanicsWithValue(t, "first", func() { Serve(nil, "pkg", func() { panic("first") }) })
}
