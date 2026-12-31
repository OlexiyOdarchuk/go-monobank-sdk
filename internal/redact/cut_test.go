package redact_test

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

func TestCut(t *testing.T) {
	assert.NoError(t, redact.Cut(nil))
	for name, err := range map[string]error{
		"512 characters": errors.New(strings.Repeat("ї", 512)),
		"in a url.Error": &url.Error{Op: "Get", URL: "http://bank.example", Err: errors.New("down")},
		"panics":         (*url.Error)(nil),
	} {
		assert.Same(t, err, redact.Cut(err), name)
	}
	long := errors.New(strings.Repeat("ї", 513))
	want := strings.Repeat("ї", 512) + "…"
	assert.EqualError(t, redact.Cut(long), want)
	cut := redact.Cut(&url.Error{Op: "Get", URL: "http://bank.example", Err: long})
	assert.EqualError(t, cut, `Get "http://bank.example": `+want)
	assert.IsType(t, &url.Error{}, cut)
	assert.ErrorIs(t, cut, long)
}
