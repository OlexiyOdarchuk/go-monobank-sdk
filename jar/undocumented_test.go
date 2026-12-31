package jar

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc/undoctest"
)

func TestUndocumented_Models(t *testing.T) {
	undoctest.Models(t, reflect.TypeFor[Client]().PkgPath(), undocumented(),
		reflect.TypeFor[infoAnswer](), reflect.TypeFor[sendAnswer]())
}

// What a warn says of an answer, "" for none.
func TestUndocumented_Answers(t *testing.T) {
	for name, tt := range map[string]struct {
		short  bool
		status int
		body   string
		want   string
	}{
		"left empty":               {body: `{"jarId":"a","amount":1,"currency":980,"title":5,"goal":"x","closed":1}`},
		"after what is left empty": {body: `{"title":5,"goal":"x","jarId":"a","amount":"x","currency":980}`, want: "amount was a string where the SDK expects an integer"},
		"currency as text":         {body: `{"jarId":"a","amount":1,"currency":"980"}`, want: "currency was a string where the SDK expects an integer"},
		"no currency":              {body: `{"jarId":"a","amount":1}`, want: "currency was missing"},
		"no jar":                   {body: `{"a":1}`, want: "jarId was missing"},
		"null":                     {body: `null`, want: "jarId was missing"},
		"not JSON":                 {body: `<html>`, want: "the body is not JSON the SDK can read"},
		"empty":                    {body: ``},
		"cut":                      {body: `{"jarId":`},
		"a code":                   {body: `{"errCode":"TMR"}`},
		"another code":             {body: `{"errCode":"Q7","jarId":5}`},
		"another status":           {status: http.StatusTeapot, body: `{"a":1}`},
		"short, currency as text":  {short: true, body: `{"extJarId":"a","currency":"zz","jarGoal":"x","jarAmount":1}`},
		"short, no jar":            {short: true, body: `{"a":1}`, want: "extJarId was missing"},
		"short, an id":             {short: true, body: `{"currency":"zz","jarGoal":"x","longJarId":5}`, want: "longJarId was an integer where the SDK expects a string"},
	} {
		t.Run(name, func(t *testing.T) {
			undoc.ResetForTests()
			t.Cleanup(undoc.ResetForTests)
			var log strings.Builder
			undoc.Configure(&undoc.Settings{Logger: slog.New(slog.NewTextHandler(&log, nil))})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.status != 0 {
					w.WriteHeader(tt.status)
				}
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()
			c, err := New(WithAPIBaseURL(srv.URL), WithSendBaseURL(srv.URL), WithRetry(1, 0, 0))
			require.NoError(t, err)
			if tt.short {
				_, err = c.ByShortID(t.Context(), "2vVf3uGx9K")
			} else {
				_, err = c.ByLongID(t.Context(), "a")
			}
			if tt.want == "" {
				assert.Empty(t, log.String())

				return
			}
			require.Error(t, err)
			assert.Contains(t, log.String(), ", and "+tt.want)
		})
	}
}

// Only a key that nobody has seen is new.
func TestUndocumented_NewFields(t *testing.T) {
	for body, want := range map[string]int{
		`{"extJarId":"a","jarAmount":1,"errCode":null,"Ps":"x","caption":"x","clientType":1,"config":{"x":1},` +
			`"googleApplePay":true,"isReplenishable":true,"jarType":"x","rate":1}`: 0,
		`{"extJarId":"a","jarAmount":1,"x":1}`:                    1,
		`{"jarId":"a","amount":1,"currency":980,"blago":true}`:    0,
		`{"jarId":"a","amount":1,"currency":980,"x":{"blago":1}}`: 1,
	} {
		undoc.ResetForTests()
		n := 0
		stop, ok := undoc.Capture(func(r *undoc.Report) {
			n++
			assert.Equal(t, undoc.NewField, r.Kind())
		})
		require.True(t, ok)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
		c, err := New(WithAPIBaseURL(srv.URL), WithSendBaseURL(srv.URL))
		require.NoError(t, err)
		if strings.Contains(body, "extJarId") {
			_, err = c.ByShortID(t.Context(), "2vVf3uGx9K")
		} else {
			_, err = c.ByLongID(t.Context(), "a")
		}
		require.NoError(t, err)
		assert.Equal(t, want, n, body)
		stop()
		srv.Close()
	}
}
