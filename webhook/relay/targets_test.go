package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

const hookPath = "/personal/webhook"
const targetsPath = "/relay/v1/targets"
const profilePath = "/personal/client-info"
const hookBody = `{"webHookUrl":"https://tickets.example/hook"}`

type targetTransport func(*http.Request) (*http.Response, error)

func (f targetTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fakeTargets(t *testing.T, r *Relay) *atomic.Int32 {
	t.Helper()
	var gets atomic.Int32
	c := &http.Client{Transport: targetTransport(func(req *http.Request) (*http.Response, error) {
		assert.Empty(t, req.Header.Get("X-Token"))
		assert.Equal(t, "GET", req.Method)
		gets.Add(1)
		if req.URL.Path == "/bad" {
			return answer(302, "", nil), nil
		}
		return answer(200, "", nil), nil
	})}
	r.api.public = c
	r.api.privileged = c
	return &gets
}

func issueForTarget(t *testing.T, r *Relay, n int) string {
	t.Helper()
	k, err := r.IssueKey(t.Context(), KeyRequest{Name: "desk", Scope: Filter{Accounts: []string{"jar"}}, MaxTargets: n})
	require.NoError(t, err)
	return k.Key.Reveal()
}

func TestSDKRegistersReadsAndClearsSlot(t *testing.T) {
	r := adminRelay(t)
	gets := fakeTargets(t, r)
	key := issueForTarget(t, r, 1)
	srv := httptest.NewTLSServer(r.APIHandler())
	defer srv.Close()
	c := personal.New(key, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
	defer c.Close()
	for _, raw := range []string{"https://tickets.example/hook", "https://second.example/hook", ""} {
		require.NoError(t, c.SetWebHook(t.Context(), raw))
		info, err := c.ClientInfo(t.Context())
		require.NoError(t, err)
		assert.Equal(t, raw, info.WebHookURL)
		assert.Equal(t, "desk", info.Name)
		assert.Empty(t, info.Accounts)
	}
	assert.EqualValues(t, 2, gets.Load())
	assert.Empty(t, r.Targets())
}

func TestTargetSlots(t *testing.T) {
	r := adminRelay(t)
	gets := fakeTargets(t, r)
	h := r.APIHandler()
	key := issueForTarget(t, r, 2)
	other := issueForTarget(t, r, 1)
	post := func(body string) *httptest.ResponseRecorder { return call(t, h, "POST", hookPath, key, body) }
	for _, tc := range []struct{ body, code string }{
		{`{}`, "BAD_REQUEST"}, {`{"webHookUrl":"","webHookUrl":""}`, "BAD_REQUEST"},
		{`{"webHookUrl":"http://private"}`, "TARGET_ADDRESS_FORBIDDEN"},
		{`{"webHookUrl":"https://127.0.0.1"}`, "TARGET_ADDRESS_FORBIDDEN"},
		{`{"webHookUrl":"https://tickets.example/bad"}`, "TARGET_CHECK_FAILED"},
		{`{"webHookUrl":"https://tickets.example","filter":{"unknown":1}}`, "BAD_FILTER"},
		{`{"webHookUrl":"https://tickets.example","filter":{"accounts":["other"]}}`, "OUT_OF_SCOPE"},
	} {
		assert.Equal(t, tc.code, errCode(t, post(tc.body)))
	}
	require.Equal(t, 200, post(`{"webHookUrl":"https://TICKETS.example:443/hook","filter":{"direction":"credit"}}`).Code)
	require.Equal(t, 200, post(hookBody).Code)
	assert.EqualValues(t, 2, gets.Load())
	require.Equal(t, 200, post(`{"webHookUrl":"https://two.example/"}`).Code)
	assert.Equal(t, "KEY_FULL", errCode(t, post(`{"webHookUrl":"https://three.example/"}`)))
	assert.JSONEq(t, `{"targets":[]}`, call(t, h, "GET", targetsPath, other, "").Body.String())
	rec := call(t, h, "GET", targetsPath, key, "")
	var list struct{ Targets []targetAnswer }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Targets, 2)
	assert.Equal(t, Credit, list.Targets[0].Filter.Direction)
	id := list.Targets[0].ID
	require.Len(t, id, 16)
	path := targetsPath + "/" + id
	assert.Equal(t, 403, call(t, h, "POST", targetsPath, key, `{}`).Code)
	assert.Equal(t, 404, call(t, h, "DELETE", path, other, "").Code)
	assert.Equal(t, 403, call(t, h, "PATCH", path, key, `{"filter":{"accounts":["other"]}}`).Code)
	assert.Equal(t, 200, call(t, h, "PATCH", path, key, `{"paused":true}`).Code)
	assert.Equal(t, 200, call(t, h, "DELETE", path, adminSecret, "").Code)
	assert.Equal(t, 200, post(`{"webHookUrl":""}`).Code)
	assert.Empty(t, r.Targets())
}

func TestAccountSlotAndExtraTargets(t *testing.T) {
	b := &fakeBank{}
	r := accountRelay(t, b, nil)
	fakeTargets(t, r)
	h := r.APIHandler()
	require.Equal(t, 200, call(t, h, "POST", hookPath, ownerToken, hookBody).Code)
	require.Equal(t, 200, call(t, h, "POST", targetsPath, ownerToken, `{"url":"https://extra.example/"}`).Code)
	rec := call(t, h, "GET", profilePath, ownerToken, "")
	assert.JSONEq(t, `{"clientId":"`+ownerID+`","name":"Owner","webHookUrl":"https://tickets.example/hook","accounts":[]}`, rec.Body.String())
	assert.EqualValues(t, 1, b.calls.Load())
	require.Equal(t, 200, call(t, h, "POST", hookPath, ownerToken, `{"webHookUrl":""}`).Code)
	assert.Len(t, r.Targets(), 1)
	assert.NotContains(t, call(t, h, "GET", profilePath, adminSecret, "").Body.String(), ownerID)
}

func TestTargetPersistenceAndRollback(t *testing.T) {
	opts := APIOptions{StateFile: filepath.Join(t.TempDir(), "state")}
	r := newAPIRelay(t, opts)
	fakeTargets(t, r)
	key := issueForTarget(t, r, 1)
	require.Equal(t, 200, call(t, r.APIHandler(), "POST", hookPath, key, hookBody).Code)
	r = newAPIRelay(t, opts)
	require.Len(t, r.Targets(), 1)
	fakeTargets(t, r)
	r.api.write = func(string, []byte) error { return errors.New("disk full") }
	for _, path := range []string{"bad", "replacement"} {
		rec := call(t, r.APIHandler(), "POST", hookPath, key, fmt.Sprintf(`{"webHookUrl":"https://two.example/%s"}`, path))
		assert.GreaterOrEqual(t, rec.Code, 400)
		assert.Equal(t, "tickets.example", r.Targets()[0].Host)
	}
	r = newAPIRelay(t, opts)
	id, _ := parseKey(key)
	require.NoError(t, r.RevokeKey(t.Context(), id))
	assert.Empty(t, r.Targets())
	assert.Empty(t, newAPIRelay(t, opts).Targets())
}

func TestDynamicDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, err := New(Options{Accounts: []string{"jar", "other"}, API: &APIOptions{IngressURL: "https://relay.example/hook"}})
		require.NoError(t, err)
		var posts int
		var body string
		r.api.public = &http.Client{Transport: targetTransport(func(req *http.Request) (*http.Response, error) {
			if req.Method == "GET" {
				return answer(200, "", nil), nil
			}
			posts++
			assert.Equal(t, "c2lnbg==", req.Header.Get("X-Sign"))
			data, err := io.ReadAll(req.Body)
			assert.NoError(t, err)
			assert.Equal(t, body, string(data))
			return answer(400, "", nil), nil
		})}
		key := issueForTarget(t, r, 1)
		h := r.APIHandler()
		require.Equal(t, 200, call(t, h, "POST", hookPath, key, `{"webHookUrl":"https://tickets.example/hook","filter":{"direction":"credit"}}`).Code)
		require.Equal(t, 200, call(t, h, "POST", hookPath, key, hookBody).Code)
		for i, s := range []string{stmt("other", "1", 10), stmt("jar", "2", -10), stmt("jar", "3", 1), stmt("jar", "4", 5)} {
			if i == 3 {
				time.Sleep(24*time.Hour + time.Second)
			}
			body = s
			require.NoError(t, r.Forward(t.Context(), delivery(t, s)))
			synctest.Wait()
		}
		assert.Equal(t, 2, posts)
		assert.Empty(t, r.Targets())
		shutdownNow(t, r)
	})
}

type adoptionBank struct {
	url string
	err error
}

func (b *adoptionBank) ClientInfo(context.Context) (*bank.ClientInfo, error) {
	return &bank.ClientInfo{WebHookURL: b.url}, nil
}
func (b *adoptionBank) SetWebHook(_ context.Context, raw string) error {
	if b.err == nil {
		b.url = raw
	}
	return b.err
}

func TestAdoptExisting(t *testing.T) {
	r := adminRelay(t)
	fakeTargets(t, r)
	b := &adoptionBank{url: "https://tickets.example/bad"}
	require.ErrorIs(t, r.AdoptExisting(t.Context(), b), failedCheck)
	assert.Empty(t, r.Targets())
	b.url = "https://tickets.example/hook"
	b.err = errors.New("bank refused")
	require.ErrorIs(t, r.AdoptExisting(t.Context(), b), b.err)
	assert.Empty(t, r.Targets())
	b.err = nil
	require.NoError(t, r.AdoptExisting(t.Context(), b))
	here, err := r.BankWebhookPointsHere(t.Context(), b)
	require.NoError(t, err)
	assert.True(t, here)
	require.NoError(t, r.AdoptExisting(t.Context(), b))
	assert.Len(t, r.Targets(), 1)
	_, err = r.BankWebhookPointsHere(t.Context(), nil)
	require.Error(t, err)
}
