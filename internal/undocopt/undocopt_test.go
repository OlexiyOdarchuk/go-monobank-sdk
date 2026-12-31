package undocopt_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

func TestInstall(t *testing.T) {
	type client struct{ pkg func() *undocopt.Package }
	installed := undocopt.Of
	t.Cleanup(func() { undocopt.Of = installed })
	called := 0
	pkg := func() *undocopt.Package {
		called++

		return &undocopt.Package{Client: undoc.ClientAcquiring}
	}

	var c client
	undocopt.Of = func(c any) *func() *undocopt.Package { return &c.(*client).pkg }
	undocopt.Install(&c, pkg)
	assert.Zero(t, called)
	assert.Equal(t, undoc.ClientAcquiring, c.pkg().Client)
}

// quoted has its value as JSON in a string.
type quoted struct{ value int }

func (q *quoted) UnmarshalJSON(b []byte) error {
	var text string
	if err := json.Unmarshal(b, &text); err != nil {
		return err
	}

	return json.Unmarshal([]byte(text), &q.value)
}

// A body that breaks off is passed over, and one with a field that does so
// is not.
func TestAnswer_Decoded_brokenOff(t *testing.T) {
	for body, looked := range map[string]bool{`{"a":""}`: true, `{"a":"1"`: false, `{"a":"x"}`: true} {
		var v struct {
			A quoted `json:"a"`
		}
		err := json.Unmarshal([]byte(body), &v)
		assert.Error(t, err)
		got := false
		var a undocopt.Answer
		a.Set(undocopt.Response{Package: func() *undocopt.Package {
			got = true

			return &undocopt.Package{Client: undoc.ClientBank, Models: undoc.NewRegistry()}
		}, Parts: func(*undocopt.Package) undoc.SeenParts { return undoc.SeenParts{} }})
		a.Decoded(&v, []byte(body), err)
		assert.Equal(t, looked, got, body)
	}
}
