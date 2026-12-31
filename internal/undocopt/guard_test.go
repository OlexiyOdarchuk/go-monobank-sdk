package undocopt_test

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// A panic in the description of a package does not reach the call.
func TestAnswer_PackageThatPanics(t *testing.T) {
	failed := errors.New("failed")
	for name, report := range map[string]func(*undocopt.Answer){
		"Decoded": func(a *undocopt.Answer) { a.Decoded(new(int), []byte("1"), nil) },
		"Missing": func(a *undocopt.Answer) { assert.Equal(t, failed, a.Missing("a", failed)) },
		"Refused": func(a *undocopt.Answer) { a.Refused(nil, false) },
	} {
		t.Run(name, func(t *testing.T) {
			undoc.ResetForTests()
			t.Cleanup(undoc.ResetForTests)
			asked := false
			var a undocopt.Answer
			a.Set(undocopt.Response{
				Logger:  slog.New(slog.DiscardHandler),
				Package: func() *undocopt.Package { asked = true; panic("description") },
			})
			assert.NotPanics(t, func() { report(&a) })
			assert.True(t, asked)
		})
	}
}
