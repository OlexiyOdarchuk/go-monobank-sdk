package undocumented_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/undocumented"
)

type account struct {
	ID      string `json:"id"`
	Balance int64  `json:"balance"`
}

const marker = "Zq7Marker"

// report is an unparsed report of a body whose every value is marker.
func report(t *testing.T) *undoc.Report {
	t.Helper()
	r := undoc.NewRegistry()
	s := undoc.SeenParts{
		Client: undoc.ClientPersonal, Attempt: 1, Status: 200,
		BodyType: reflect.TypeFor[account](), Body: []byte(`{"id":"` + marker + `","balance":"` + marker + `"}`),
	}

	return r.Unparsed(undoc.UnlistedEndpoint, undoc.ReturnedDecodeError, s.Seen())
}

func TestKindsMatchThePayload(t *testing.T) {
	for k, want := range map[undoc.Kind]undocumented.Kind{
		undoc.UnknownValue:     undocumented.UnknownValue,
		undoc.Unparsed:         undocumented.Unparsed,
		undoc.UnexpectedStatus: undocumented.UnexpectedStatus,
		undoc.NewField:         undocumented.NewField,
	} {
		assert.Equal(t, string(want), k.String())
	}
}

func TestReport(t *testing.T) {
	in := report(t)
	rep := undocumented.NewReport(in)
	assert.Equal(t, undocumented.Unparsed, rep.Kind())
	assert.Equal(t, "endpoint:unlisted", rep.Where())
	assert.Equal(t, in.Signature(), rep.Signature())
	assert.Regexp(t, `^[0-9a-f]{64}$`, rep.Signature())
	assert.True(t, strings.HasPrefix(rep.IssueURL(), undoc.IssueBaseURL), rep.IssueURL())
	assert.Equal(t, in.Warn(), rep.Message())
	assert.Contains(t, rep.Message(), "nothing has been sent")

	j := rep.JSON()
	require.True(t, json.Valid(j))
	j[0] = 'x'
	assert.Equal(t, byte('{'), rep.JSON()[0], "JSON returns a copy")

	var out bytes.Buffer
	type holder struct {
		Report undocumented.Report
		report undocumented.Report
	}
	h := holder{rep, rep}
	for _, v := range []any{rep, &rep, h, &h, struct{ h holder }{h}, struct{ h *holder }{&h}} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%p", "%t", "%c", "%b", "%o", "%e", "%U"} {
			fmt.Fprintf(&out, verb+" ", v)
		}
	}
	slog.New(slog.NewJSONHandler(&out, nil)).Info("x", "report", rep)
	slog.New(slog.NewTextHandler(&out, nil)).Info("x", "report", rep)
	b, err := json.Marshal(h)
	require.NoError(t, err)
	out.Write(b)
	out.WriteString(rep.IssueURL() + rep.Message() + string(rep.JSON()))
	assert.NotContains(t, out.String(), marker)
	assert.NotContains(t, out.String(), "undoc.Report=&", "fmt never prints the report's internals")
	assert.Contains(t, out.String(), rep.Signature())
}

func TestZeroReport(t *testing.T) {
	var rep undocumented.Report
	assert.NotPanics(t, func() {
		assert.Empty(t, rep.Kind())
		assert.Empty(t, rep.Where())
		assert.Empty(t, rep.Signature())
		assert.Empty(t, rep.IssueURL())
		assert.Empty(t, rep.Message())
		assert.Nil(t, rep.JSON())
		assert.Equal(t, "{kind: where: signature: issue:}", fmt.Sprint(rep))
	})
}

func TestConfigure(t *testing.T) {
	undoc.ResetForTests()
	t.Cleanup(undoc.ResetForTests)

	l := slog.New(slog.DiscardHandler)
	var got []undocumented.Report
	undocumented.Configure(undocumented.Config{Autoreport: true, Logger: l,
		OnReport: func(r undocumented.Report) { got = append(got, r) }})
	s := undoc.Current()
	assert.True(t, s.Autoreport)
	assert.Same(t, l, s.Logger)
	require.NotNil(t, s.OnReport)
	in := report(t)
	s.OnReport(in)
	require.Len(t, got, 1)
	assert.Equal(t, in.Signature(), got[0].Signature())

	// A later call replaces the whole configuration.
	undocumented.Configure(undocumented.Config{})
	assert.Equal(t, undoc.Settings{}, undoc.Current())
}

func TestConfigureConcurrently(t *testing.T) {
	undoc.ResetForTests()
	t.Cleanup(undoc.ResetForTests)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 100 {
				undocumented.Configure(undocumented.Config{Autoreport: (i+j)%2 == 0,
					OnReport: func(undocumented.Report) {}})
				_ = undoc.Current()
				_ = undoc.Logger(nil)
			}
		})
	}
	wg.Wait()
	assert.NotNil(t, undoc.Current().OnReport)
}
