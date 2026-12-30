package monobanktest

import (
	"log/slog"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/undocumented"
)

// notice does what a client does with an answer whose field has another
// type than its model.
func notice(status int) *undoc.Report {
	type model struct {
		Amount int64 `json:"amount"`
	}
	s := undoc.SeenParts{
		Client: undoc.ClientPersonal, Attempt: 1, Status: status,
		BodyType: reflect.TypeFor[model](), Body: []byte(`{"amount":"Zq7Marker"}`),
	}
	rep := undoc.NewRegistry().Unparsed(undoc.WebhookStatement, undoc.Answered400, s.Seen())
	if status == 200 {
		rep = undoc.NewRegistry().Unparsed(undoc.EndpointOf(undoc.ClientPersonal, "GET", "/personal/client-info").Where(),
			undoc.ReturnedDecodeError, s.Seen())
	}
	undoc.Publish(slog.New(slog.DiscardHandler), rep, undoc.Via{KeysFromBank: true})

	return rep
}

func TestCaptureReports(t *testing.T) {
	undoc.ResetForTests()
	t.Cleanup(undoc.ResetForTests)
	undocumented.Configure(undocumented.Config{Autoreport: true, OnReport: func(undocumented.Report) {
		t.Error("the application's OnReport was called")
	}})
	for range 2 {
		t.Run("test", func(t *testing.T) {
			reports := CaptureReports(t)
			sent := notice(200)
			notice(200)
			require.Len(t, reports, 1, "at once, and once per report")
			rep := <-reports
			assert.Equal(t, undocumented.Unparsed, rep.Kind())
			assert.Equal(t, "GET /personal/client-info", rep.Where())
			assert.Equal(t, sent.JSON(), rep.JSON())
			assert.NotContains(t, string(rep.JSON())+rep.Message(), "Zq7Marker")
			assert.True(t, undoc.Current().Autoreport)
			undocumented.Configure(undocumented.Config{})
			assert.False(t, undoc.Current().Autoreport, "consent withdrawn during a capture stays withdrawn")
			undocumented.Configure(undocumented.Config{Autoreport: true})
			notice(400)
			assert.Len(t, reports, 1, "a Configure in the code under test changes nothing")
		})
	}
	assert.False(t, undoc.Stopped())
}

func TestCaptureReports_OneAtATime(t *testing.T) {
	undoc.ResetForTests()
	t.Cleanup(undoc.ResetForTests)
	CaptureReports(t)
	rec := run(t, func(tb testing.TB) { CaptureReports(tb) })
	assert.Contains(t, rec.fatal, "CaptureReports")
}
