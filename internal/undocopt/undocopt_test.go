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

// Without a wish for reports the end of a call costs nothing: not even the
// endpoint is looked up.
func TestAnswer_Done_onlyWhenAskedFor(t *testing.T) {
	for name, tt := range map[string]struct {
		settings *undoc.Settings
		want     int
	}{
		"default":  {nil, 0},
		"OnReport": {&undoc.Settings{OnReport: func(*undoc.Report) {}}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			undoc.ResetForTests()
			t.Cleanup(undoc.ResetForTests)
			undoc.Configure(tt.settings)
			looked := 0
			answer := undocopt.Response{
				Method: "GET", Path: "/personal/client-info", Status: 200,
				Package: func() *undocopt.Package {
					looked++

					return &undocopt.Package{Client: undoc.ClientPersonal, Models: undoc.NewRegistry()}
				},
				Parts: func(*undocopt.Package) undoc.SeenParts { return undoc.SeenParts{Attempt: 1} },
			}
			var a undocopt.Answer
			var v struct{}
			body := []byte(`{}`)
			a.Set(answer)
			a.Decoded(&v, body, nil)
			looked = 0
			a.Done()
			assert.Equal(t, tt.want, looked)
		})
	}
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
