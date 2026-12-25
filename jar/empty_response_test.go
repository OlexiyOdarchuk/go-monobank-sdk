package jar_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// clientFor returns a client whose two endpoints answer 200 with body.
func clientFor(t *testing.T, body string) *jar.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c, err := jar.New(jar.WithAPIBaseURL(srv.URL), jar.WithSendBaseURL(srv.URL))
	require.NoError(t, err)

	return c
}

func assertError200(t *testing.T, err error, body, text string) {
	t.Helper()
	var apiErr *jar.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusOK, apiErr.StatusCode)
	assert.Equal(t, body, string(apiErr.Body))
	assert.Equal(t, text, err.Error())
}

func TestByLongID_errCodeIn200(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"errCode only", `{"errCode":"NOT_FOUND"}`, "jar: 200 NOT_FOUND"},
		{"with errText", `{"errCode":"NOT_FOUND","errText":"jar not found"}`, "jar: 200 NOT_FOUND: jar not found"},
		{"errText not a string", `{"errCode":"NOT_FOUND","errText":123}`, "jar: 200 NOT_FOUND"},
		{"with jar fields", `{"errCode":"TMR","jarId":"abc123","amount":1}`, "jar: rate limited: jar: 200 TMR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info, err := clientFor(t, tc.body).ByLongID(context.Background(), "abc123")
			assert.Nil(t, info)
			assertError200(t, err, tc.body, tc.want)
		})
	}
}

func TestResponse200WithoutJarFields(t *testing.T) {
	const noFields = "jar: response has no jar fields: jar: 200"
	for _, tc := range []struct{ name, body, want string }{
		{"empty object", `{}`, noFields},
		{"null", `null`, noFields},
		{"unknown fields only", `{"ok":true}`, noFields},
		{"jar fields are null", `{"jarId":null,"amount":null,"extJarId":null,"jarAmount":null}`, noFields},
		{"empty errCode only", `{"errCode":""}`, noFields},
		{"errorDescription", `{"errorDescription":"Too many requests"}`, noFields + ": Too many requests"},
		// Reported as the errCode, which is the better reason; see errcode_type_test.go.
		{"numeric errCode", `{"errCode":404,"errText":"not found"}`, "jar: 200 404: not found"},
		{"errCode of no code type", `{"errCode":true,"errText":"not found"}`, "jar: errCode is neither a string nor a number: jar: 200: not found"},
	} {
		t.Run(tc.name+"/ByLongID", func(t *testing.T) {
			info, err := clientFor(t, tc.body).ByLongID(context.Background(), "abc123")
			assert.Nil(t, info)
			assertError200(t, err, tc.body, tc.want)
		})
		t.Run(tc.name+"/ByShortID", func(t *testing.T) {
			info, err := clientFor(t, tc.body).ByShortID(context.Background(), "shortXY")
			assert.Nil(t, info)
			assertError200(t, err, tc.body, tc.want)
		})
	}
}

// One field of the jar is enough, and a zero amount is a value.
func TestResponse200WithOneJarField(t *testing.T) {
	for _, body := range []string{`{"jarId":"abc123"}`, `{"amount":0}`, `{"goal":0}`} {
		_, err := clientFor(t, body).ByLongID(context.Background(), "abc123")
		assert.NoError(t, err, body)
	}
	for _, body := range []string{`{"extJarId":"ext"}`, `{"longJarId":"long"}`, `{"jarAmount":0}`, `{"jarGoal":0}`} {
		_, err := clientFor(t, body).ByShortID(context.Background(), "shortXY")
		assert.NoError(t, err, body)
	}
}

// No successful /bank/jar body has been seen live, so its descriptive
// fields mark a jar too.
func TestByLongID_descriptiveFieldMarksJar(t *testing.T) {
	for _, tc := range []struct {
		body string
		want jar.Info
	}{
		{`{"title":"Збір"}`, jar.Info{Title: "Збір"}},
		{`{"ownerName":"Власник"}`, jar.Info{OwnerName: "Власник"}},
		{`{"currency":980}`, jar.Info{Currency: 980}},
	} {
		info, err := clientFor(t, tc.body).ByLongID(context.Background(), "abc123")
		if assert.NoError(t, err, tc.body) {
			assert.Equal(t, &tc.want, info, tc.body)
		}
	}
}

// The fields and their types as send.monobank.ua answered for public
// jars on 2026-12-17; the values are made up.
func TestByShortID_realResponseShape(t *testing.T) {
	const body = `{
		"clientType":"x","Ps":"x","name":"Збір","avatar":"https://example.com/a.png",
		"currency":"980","isReplenishable":true,"description":"опис",
		"jarGoal":100000,"jarAmount":4242,"extJarId":"extABC123","ownerName":"Власник",
		"jarStatus":"ACTIVE","jarType":"x","isTrusted":true,"caption":"",
		"config":{},"googleApplePay":true,"rate":{}
	}`
	info, err := clientFor(t, body).ByShortID(context.Background(), "shortXY")
	require.NoError(t, err)
	assert.Equal(t, &jar.SendInfo{
		Name:        "Збір",
		Description: "опис",
		Avatar:      "https://example.com/a.png",
		JarAmount:   4242,
		JarGoal:     100000,
		JarStatus:   "ACTIVE",
		IsTrusted:   true,
		LongJarID:   "extABC123",
	}, info)
}
