package jar_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// The endpoints are undocumented, so what a jar can do without does not fail
// the answer when its JSON type changes. The id, the balance and the
// currency stay strict.
func TestOptionalFieldsOfAnotherType(t *testing.T) {
	answer := func(t *testing.T, body map[string]any) *jar.Client {
		t.Helper()
		b, err := json.Marshal(body)
		require.NoError(t, err)
		c, err := jar.New(jar.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, nil
		})}))
		require.NoError(t, err)

		return c
	}
	other := []any{map[string]any{"s3cret": 1}, []any{"s3cret"}}

	info := map[string]any{
		"jarId": "abc", "amount": 100, "currency": 980, "title": "t", "ownerName": "o", "ownerIcon": "i", "goal": 200,
		"description": "d", "closed": true,
	}
	want := jar.Info{
		JarID: "abc", Amount: 100, Currency: 980, Title: "t", OwnerName: "o", OwnerIcon: "i", Goal: 200,
		Description: "d", Closed: true, HasClosed: true,
	}
	got, err := answer(t, info).ByLongID(t.Context(), "abc")
	require.NoError(t, err)
	assert.Equal(t, want, *got)
	for field, clear := range map[string]func(*jar.Info){
		"title":       func(i *jar.Info) { i.Title = "" },
		"ownerName":   func(i *jar.Info) { i.OwnerName = "" },
		"ownerIcon":   func(i *jar.Info) { i.OwnerIcon = "" },
		"goal":        func(i *jar.Info) { i.Goal = 0 },
		"description": func(i *jar.Info) { i.Description = "" },
		"closed":      func(i *jar.Info) { i.Closed, i.HasClosed = false, false },
	} {
		for _, v := range append(other, nil) {
			body, w := clone(info), want
			body[field] = v
			clear(&w)
			got, err := answer(t, body).ByLongID(t.Context(), "abc")
			if assert.NoError(t, err, field) {
				assert.Equal(t, w, *got, field)
			}
		}
	}
	for _, field := range []string{"jarId", "amount", "currency"} {
		for _, v := range other {
			body := clone(info)
			body[field] = v
			_, err := answer(t, body).ByLongID(t.Context(), "abc")
			require.ErrorContains(t, err, field)
			assert.NotContains(t, err.Error(), "s3cret")
		}
	}

	send := map[string]any{
		"extJarId": "abc", "jarAmount": 100, "currency": "980", "name": "n", "avatar": "a", "jarGoal": 200, "jarStatus": "ACTIVE",
		"isTrusted": true, "ownerName": "o", "description": "d",
	}
	wantSend := jar.SendInfo{
		LongJarID: "abc", JarAmount: 100, HasJarAmount: true, Currency: 980, Name: "n", Avatar: "a", JarGoal: 200, JarStatus: "ACTIVE",
		IsTrusted: true, OwnerName: "o", Description: "d",
	}
	gotSend, err := answer(t, send).ByShortID(t.Context(), "client123")
	require.NoError(t, err)
	assert.Equal(t, wantSend, *gotSend)
	for field, clear := range map[string]func(*jar.SendInfo){
		"name":        func(i *jar.SendInfo) { i.Name = "" },
		"avatar":      func(i *jar.SendInfo) { i.Avatar = "" },
		"jarGoal":     func(i *jar.SendInfo) { i.JarGoal = 0 },
		"jarStatus":   func(i *jar.SendInfo) { i.JarStatus = "" },
		"isTrusted":   func(i *jar.SendInfo) { i.IsTrusted = false },
		"ownerName":   func(i *jar.SendInfo) { i.OwnerName = "" },
		"description": func(i *jar.SendInfo) { i.Description = "" },
	} {
		for _, v := range append(other, nil) {
			body, w := clone(send), wantSend
			body[field] = v
			clear(&w)
			got, err := answer(t, body).ByShortID(t.Context(), "client123")
			if assert.NoError(t, err, field) {
				assert.Equal(t, w, *got, field)
			}
		}
	}
	for _, field := range []string{"extJarId", "jarAmount"} {
		for _, v := range other {
			body := clone(send)
			body[field] = v
			_, err := answer(t, body).ByShortID(t.Context(), "client123")
			require.ErrorContains(t, err, field)
			assert.NotContains(t, err.Error(), "s3cret")
		}
	}
}

// A goal that could not be read is not a jar.
func TestByShortID_onlyAGoalOfAnotherType(t *testing.T) {
	for goal, ok := range map[string]bool{`5`: true, `0`: true, `{"x":1}`: false, `"5"`: false, `null`: false, `1.5`: false} {
		c, err := jar.New(jar.WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			body := io.NopCloser(strings.NewReader(`{"jarGoal":` + goal + `}`))

			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: body, Request: r}, nil
		})}))
		require.NoError(t, err)
		_, err = c.ByShortID(t.Context(), "client123")
		var apiErr *jar.APIError
		assert.Equal(t, !ok, errors.As(err, &apiErr), "%s: %v", goal, err)
	}
}

func clone(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}

	return out
}
