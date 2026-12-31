package jar_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathidtest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

func TestByLongID_success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/bank/jar/abc123", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jarId":"abc123","title":"Test","ownerName":"Doe","amount":12345,"goal":100000,"currency":980,"ownerIcon":"https://x"}`))
	}))
	defer srv.Close()

	c, errNew := jar.New(jar.WithAPIBaseURL(srv.URL))
	require.NoError(t, errNew)
	info, err := c.ByLongID(context.Background(), "abc123")
	require.NoError(t, err)
	assert.Equal(t, "abc123", info.JarID)
	assert.Equal(t, "Test", info.Title)
	assert.Equal(t, int64(12345), info.Amount)
	assert.Equal(t, int64(100000), info.Goal)
	assert.Equal(t, 980, info.Currency)
}

func TestByLongID_notFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errCode":"NOT_FOUND","errText":"jar not found"}`))
	}))
	defer srv.Close()

	c, errNew := jar.New(jar.WithAPIBaseURL(srv.URL))
	require.NoError(t, errNew)
	_, err := c.ByLongID(context.Background(), "missing")
	assert.ErrorIs(t, err, jar.ErrNotFound)
}

func TestByLongID_tmrError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"errCode":"TMR","errText":"Too many requests"}`))
	}))
	defer srv.Close()

	c, errNew := jar.New(jar.WithAPIBaseURL(srv.URL), jar.WithRetry(1, 0, 0))
	require.NoError(t, errNew)
	_, err := c.ByLongID(context.Background(), "x")
	var apiErr *jar.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "TMR", apiErr.ErrCode)
	assert.Equal(t, http.StatusTooManyRequests, apiErr.StatusCode)
}

func TestByLongID_blankID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected request")
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	c, err := jar.New(jar.WithAPIBaseURL(srv.URL))
	require.NoError(t, err)
	for _, id := range pathidtest.Refused() {
		_, err := c.ByLongID(t.Context(), id)
		require.ErrorIs(t, err, jar.ErrEmptyJarID)
		require.EqualError(t, err, jar.ErrEmptyJarID.Error())
	}
}

func TestByLongID_acceptedID(t *testing.T) {
	for id, segment := range pathidtest.Accepted() {
		var sent atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sent.Add(1)
			assert.Equal(t, "/bank/jar/"+segment, r.RequestURI)
			_, _ = w.Write([]byte(`{"jarId":"abc","title":"T","ownerName":"O","amount":1,"goal":2,"currency":980}`))
		}))
		t.Cleanup(srv.Close)
		c, err := jar.New(jar.WithAPIBaseURL(srv.URL))
		require.NoError(t, err)
		_, err = c.ByLongID(t.Context(), id)
		require.NoError(t, err)
		assert.EqualValues(t, 1, sent.Load())
	}
}

func TestByShortID_success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/handler", r.URL.Path)

		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "hello", body["c"])
		assert.Equal(t, "shortXY", body["clientId"])
		assert.NotEmpty(t, body["Pc"])

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"name":"Bake Sale",
			"description":"Cake for kids",
			"avatar":"https://x",
			"jarAmount":4242,
			"jarGoal":100000,
			"jarStatus":"ACTIVE",
			"isTrusted":true,
			"longJarId":"longABC123"
		}`))
	}))
	defer srv.Close()

	c, errNew := jar.New(jar.WithSendBaseURL(srv.URL))
	require.NoError(t, errNew)
	info, err := c.ByShortID(context.Background(), "shortXY")
	require.NoError(t, err)
	assert.Equal(t, "Bake Sale", info.Name)
	assert.Equal(t, int64(4242), info.JarAmount)
	assert.Equal(t, int64(100000), info.JarGoal)
	assert.True(t, info.IsTrusted)
	assert.Equal(t, "longABC123", info.LongJarID)
}

func TestByShortID_extJarId(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"x","extJarId":"extXYZ"}`))
	}))
	defer srv.Close()

	c, errNew := jar.New(jar.WithSendBaseURL(srv.URL))
	require.NoError(t, errNew)
	info, err := c.ByShortID(context.Background(), "y")
	require.NoError(t, err)
	assert.Equal(t, "extXYZ", info.LongJarID)
}

func TestByShortID_errCodeIn200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"errCode":"NOT_FOUND","errText":"jar not found"}`))
	}))
	defer srv.Close()

	c, errNew := jar.New(jar.WithSendBaseURL(srv.URL))
	require.NoError(t, errNew)
	_, err := c.ByShortID(context.Background(), "x")
	var apiErr *jar.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "NOT_FOUND", apiErr.ErrCode)
}

func TestByShortID_errCodeIn200WithoutErrText(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantText string
	}{
		{"errCode only", `{"errCode":"NOT_FOUND"}`, "jar: 200 NOT_FOUND"},
		{"empty errText", `{"errCode":"NOT_FOUND","errText":""}`, "jar: 200 NOT_FOUND"},
		{"null errText", `{"errCode":"NOT_FOUND","errText":null}`, "jar: 200 NOT_FOUND"},
		{"errText not a string", `{"errCode":"NOT_FOUND","errText":123}`, "jar: 200 NOT_FOUND"},
		{"errorDescription", `{"errCode":"TMR","errorDescription":"Too many requests"}`, "jar: rate limited: jar: 200 TMR: Too many requests"},
		{"other fields", `{"errCode":"NOT_FOUND","longJarId":"longABC123","name":"Bake Sale"}`, "jar: 200 NOT_FOUND"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c, errNew := jar.New(jar.WithSendBaseURL(srv.URL))
			require.NoError(t, errNew)
			info, err := c.ByShortID(context.Background(), "shortXY")
			assert.Nil(t, info)
			var apiErr *jar.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusOK, apiErr.StatusCode)
			assert.Equal(t, tc.body, string(apiErr.Body))
			// Equal, not Contains: nothing else from the body and no
			// jar id may reach the error text.
			assert.Equal(t, tc.wantText, err.Error())
		})
	}
}

func TestByShortID_emptyErrCodeIsSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"errCode":"","errText":"","name":"Bake Sale","longJarId":"longABC123"}`))
	}))
	defer srv.Close()

	c, errNew := jar.New(jar.WithSendBaseURL(srv.URL))
	require.NoError(t, errNew)
	info, err := c.ByShortID(context.Background(), "shortXY")
	require.NoError(t, err)
	assert.Equal(t, "Bake Sale", info.Name)
	assert.Equal(t, "longABC123", info.LongJarID)
}

func TestByShortID_emptyID(t *testing.T) {
	c, errNew := jar.New()
	require.NoError(t, errNew)
	_, err := c.ByShortID(context.Background(), "")
	require.Error(t, err)
}

func TestByLongID_errorDescriptionFormat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"errorDescription":"Too many requests"}`))
	}))
	defer srv.Close()

	c, errNew := jar.New(jar.WithAPIBaseURL(srv.URL), jar.WithRetry(1, 0, 0))
	require.NoError(t, errNew)
	_, err := c.ByLongID(context.Background(), "x")
	var apiErr *jar.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "Too many requests", apiErr.ErrorDescription)
	assert.Equal(t, `{"errorDescription":"Too many requests"}`, string(apiErr.Body))
	assert.Equal(t, "jar: rate limited: jar: 429: Too many requests", err.Error())
}

func TestByLongID_nonJSONError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`<html>bad gateway</html>`))
	}))
	defer srv.Close()

	c, errNew := jar.New(jar.WithAPIBaseURL(srv.URL), jar.WithRetry(1, 0, 0))
	require.NoError(t, errNew)
	_, err := c.ByLongID(context.Background(), "x")
	var apiErr *jar.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	// The body stays on the error for a caller who reads it; the
	// error text carries the status only.
	assert.Equal(t, `<html>bad gateway</html>`, string(apiErr.Body))
	assert.Equal(t, "jar: 502", err.Error())
}

func TestAPIError_Error(t *testing.T) {
	e := &jar.APIError{StatusCode: 429, ErrCode: "TMR", ErrText: "boom"}
	assert.Contains(t, e.Error(), "429")
	assert.Contains(t, e.Error(), "TMR")
}

func TestErrNotFoundExported(t *testing.T) {
	// Sanity: errors.Is plays nicely with ErrNotFound.
	assert.True(t, errors.Is(jar.ErrNotFound, jar.ErrNotFound))
}
