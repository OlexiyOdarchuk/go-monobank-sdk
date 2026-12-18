package relay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const adminSecret = "admin-secret-for-tests-0123456789abcdef"

// call sends one request to h from client address remote ("" keeps
// httptest's 192.0.2.1:1234).
func call(t *testing.T, h http.Handler, method, path, token, body string, remote ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("X-Token", token)
	}
	if len(remote) > 0 {
		req.RemoteAddr = remote[0]
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, "1", rec.Header().Get(ProtocolHeader), "%s %s: every answer carries X-Mono-Relay", method, path)

	return rec
}

// errCode reads the errCode of an error answer.
func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var e struct {
		ErrCode string `json:"errCode"`
		ErrText string `json:"errText"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &e), rec.Body.String())
	require.NotEmpty(t, e.ErrText)

	return e.ErrCode
}

func adminRelay(t *testing.T) *Relay {
	t.Helper()

	return newAPIRelay(t, APIOptions{AdminSecret: NewSecret(adminSecret)})
}

func TestInfoNeedsNoCredential(t *testing.T) {
	h := adminRelay(t).APIHandler()
	rec := call(t, h, http.MethodGet, "/relay/v1/info", "", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"protocol":"relay/1"}`, rec.Body.String())
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
}

func TestBankPathsAreNeverServed(t *testing.T) {
	h := adminRelay(t).APIHandler()
	for _, path := range []string{"/bank/sync", "/bank/currency", "/bank", "/bank/", "/bank/sync?x=1"} {
		for _, token := range []string{"", adminSecret} {
			rec := call(t, h, http.MethodGet, path, token, "")
			assert.Equal(t, http.StatusNotFound, rec.Code, path)
			assert.Equal(t, "NOT_FOUND", errCode(t, rec), path)
		}
	}
}

func TestUnknownEndpointsAre404(t *testing.T) {
	h := adminRelay(t).APIHandler()
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/"},
		{http.MethodGet, "/relay/v1/nothing"},
		{http.MethodPost, "/relay/v1/info"},
		{http.MethodDelete, "/relay/v1/keys"},
		{http.MethodGet, "/relay/v1/keys/abcdefgh23"},
		{http.MethodGet, "/relay/v2/info"},
	} {
		rec := call(t, h, tc.method, tc.path, adminSecret, "")
		assert.Equal(t, http.StatusNotFound, rec.Code, "%s %s", tc.method, tc.path)
		assert.Equal(t, "NOT_FOUND", errCode(t, rec))
	}
}

func TestWithoutAPIEveryPathIs404(t *testing.T) {
	r, err := New(Options{})
	require.NoError(t, err)
	rec := call(t, r.APIHandler(), http.MethodGet, "/relay/v1/info", "", "")
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestShuttingDownAnswers503(t *testing.T) {
	r := adminRelay(t)
	require.NoError(t, r.Shutdown(context.Background()))
	rec := call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", adminSecret, "")
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "SHUTTING_DOWN", errCode(t, rec))
	rec = call(t, r.APIHandler(), http.MethodGet, "/bank/sync", "", "")
	assert.Equal(t, http.StatusNotFound, rec.Code, "/bank/* stays 404")
}

func TestWhoami(t *testing.T) {
	r := adminRelay(t)
	h := r.APIHandler()
	issued, err := r.IssueKey(context.Background(), KeyRequest{
		Name: "bot", Scope: Filter{Direction: Credit}, MaxTargets: 2, ExpiresAt: time.Unix(4_102_444_800, 0),
	})
	require.NoError(t, err)

	rec := call(t, h, http.MethodGet, "/relay/v1/whoami", issued.Key.Reveal(), "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"kind":"key","id":"`+issued.Info.ID+`","name":"bot","scope":{"direction":"credit"},
		"maxTargets":2,"expiresAt":4102444800}`, rec.Body.String())

	rec = call(t, h, http.MethodGet, "/relay/v1/whoami", adminSecret, "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"kind":"admin","id":"admin","name":"admin","scope":{},"maxTargets":null,"expiresAt":null}`,
		rec.Body.String())
}

func TestCredentialsThatAreNotAccepted(t *testing.T) {
	r := adminRelay(t)
	h := r.APIHandler()
	issued, err := r.IssueKey(context.Background(), KeyRequest{})
	require.NoError(t, err)
	key := issued.Key.Reveal()
	last := "A"
	if strings.HasSuffix(key, "A") {
		last = "B"
	}
	wrongSecret := key[:len(key)-1] + last

	rec := call(t, h, http.MethodGet, "/relay/v1/whoami", "", "")
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, "UNAUTHORIZED", errCode(t, rec))

	for name, token := range map[string]string{
		"unknown key id":         "mrk_zzzzzzzzzz_" + key[15:],
		"wrong secret":           wrongSecret,
		"admin secret, one more": adminSecret + "x",
		"anything else":          "some-token",
		"admin secret as a key":  "mrk_" + adminSecret,
	} {
		got := call(t, h, http.MethodGet, "/relay/v1/whoami", token, "")
		assert.Equal(t, http.StatusForbidden, got.Code, name)
		assert.Equal(t, "FORBIDDEN", errCode(t, got), name)
	}

	req := httptest.NewRequest(http.MethodGet, "/relay/v1/whoami", nil)
	req.Header.Add("X-Token", adminSecret)
	req.Header.Add("X-Token", adminSecret)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code, "X-Token twice is not accepted")
}

func TestExpiredKeyIsRefused(t *testing.T) {
	r := adminRelay(t)
	issued, err := r.IssueKey(context.Background(), KeyRequest{ExpiresAt: time.Now().Add(time.Hour)})
	require.NoError(t, err)
	r.api.mu.Lock()
	r.api.keys[issued.Info.ID].meta.expiresAt = time.Now().Add(-time.Second)
	r.api.mu.Unlock()
	rec := call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", issued.Key.Reveal(), "")
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestKeysOverHTTP(t *testing.T) {
	r := adminRelay(t)
	h := r.APIHandler()

	rec := call(t, h, http.MethodPost, "/relay/v1/keys", adminSecret,
		`{"name":"family bot","scope":{"accounts":["jar-1"],"direction":"credit"},"maxTargets":2,"expiresAt":4102444800}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var issued struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &issued))
	id, ok := parseKey(issued.Key)
	require.True(t, ok)
	require.Equal(t, id, issued.ID)
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))

	rec = call(t, h, http.MethodGet, "/relay/v1/keys", adminSecret, "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), issued.Key[15:], "a key is shown only when issued")
	var list struct {
		Keys []map[string]any `json:"keys"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Keys, 1)
	assert.Equal(t, issued.ID, list.Keys[0]["id"])
	assert.Equal(t, "family bot", list.Keys[0]["name"])
	assert.InDelta(t, 2, list.Keys[0]["maxTargets"], 0)
	assert.Nil(t, list.Keys[0]["lastUsedAt"])

	// The new key works, but may not manage keys.
	rec = call(t, h, http.MethodGet, "/relay/v1/whoami", issued.Key, "")
	require.Equal(t, http.StatusOK, rec.Code)
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/relay/v1/keys", ""},
		{http.MethodPost, "/relay/v1/keys", "{}"},
		{http.MethodPatch, "/relay/v1/keys/" + issued.ID, `{"maxTargets":9}`},
		{http.MethodDelete, "/relay/v1/keys/" + issued.ID, ""},
	} {
		got := call(t, h, tc.method, tc.path, issued.Key, tc.body)
		assert.Equal(t, http.StatusForbidden, got.Code, "%s %s", tc.method, tc.path)
		assert.Equal(t, "FORBIDDEN", errCode(t, got))
	}

	rec = call(t, h, http.MethodPatch, "/relay/v1/keys/"+issued.ID, adminSecret,
		`{"name":"renamed","scope":{},"expiresAt":null}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var patched map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &patched))
	assert.Equal(t, "renamed", patched["name"])
	assert.Equal(t, map[string]any{}, patched["scope"])
	assert.Nil(t, patched["expiresAt"])
	assert.NotNil(t, patched["lastUsedAt"], "the key was used for whoami")

	rec = call(t, h, http.MethodDelete, "/relay/v1/keys/"+issued.ID, adminSecret, "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, rec.Body.String())
	rec = call(t, h, http.MethodGet, "/relay/v1/whoami", issued.Key, "")
	assert.Equal(t, http.StatusForbidden, rec.Code, "a revoked key is refused")
	rec = call(t, h, http.MethodDelete, "/relay/v1/keys/"+issued.ID, adminSecret, "")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "NOT_FOUND", errCode(t, rec))
	rec = call(t, h, http.MethodPatch, "/relay/v1/keys/../keys", adminSecret, "{}")
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestTooManyKeysOverHTTP(t *testing.T) {
	r := newAPIRelay(t, APIOptions{AdminSecret: NewSecret(adminSecret), MaxKeys: 1})
	h := r.APIHandler()
	require.Equal(t, http.StatusOK, call(t, h, http.MethodPost, "/relay/v1/keys", adminSecret, "{}").Code)
	rec := call(t, h, http.MethodPost, "/relay/v1/keys", adminSecret, "{}")
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, "FORBIDDEN", errCode(t, rec))
}

func TestKeyBodiesAreReadStrictly(t *testing.T) {
	h := adminRelay(t).APIHandler()
	tests := []struct {
		name, body, code string
	}{
		{"empty object", `{}`, ""},
		{"expiresAt null", `{"expiresAt":null}`, ""},
		{"escaped key", `{"name":"x"}`, ""},
		{"empty body", ``, "BAD_REQUEST"},
		{"array", `[]`, "BAD_REQUEST"},
		{"two values", `{} {}`, "BAD_REQUEST"},
		{"trailing text", `{"name":"x"}x`, "BAD_REQUEST"},
		{"repeated key", `{"name":"a","name":"b"}`, "BAD_REQUEST"},
		{"repeated key after unescaping", `{"name":"a","name":"b"}`, "BAD_REQUEST"},
		{"repeated scope", `{"scope":{},"scope":{"direction":"debit"}}`, "BAD_REQUEST"},
		{"scope in another case after it", `{"scope":{"direction":"credit"},"SCOPE":null}`, "BAD_REQUEST"},
		{"unknown field", `{"name":"x","admin":true}`, "BAD_REQUEST"},
		{"name not a string", `{"name":1}`, "BAD_REQUEST"},
		{"name null", `{"name":null}`, "BAD_REQUEST"},
		{"name with a lone surrogate", `{"name":"\ud800"}`, "BAD_REQUEST"},
		{"name with invalid UTF-8", "{\"name\":\"\xff\"}", "BAD_REQUEST"},
		{"maxTargets 0", `{"maxTargets":0}`, "BAD_REQUEST"},
		{"maxTargets -1", `{"maxTargets":-1}`, "BAD_REQUEST"},
		{"maxTargets 1.0", `{"maxTargets":1.0}`, "BAD_REQUEST"},
		{"maxTargets 1e1", `{"maxTargets":1e1}`, "BAD_REQUEST"},
		{"maxTargets string", `{"maxTargets":"2"}`, "BAD_REQUEST"},
		{"maxTargets too big", `{"maxTargets":9223372036854775808}`, "BAD_REQUEST"},
		{"expiresAt in the past", `{"expiresAt":1}`, "BAD_REQUEST"},
		{"expiresAt -0", `{"expiresAt":-0}`, "BAD_REQUEST"},
		{"expiresAt a string", `{"expiresAt":"2030-01-01"}`, "BAD_REQUEST"},
		{"scope null", `{"scope":null}`, "BAD_FILTER"},
		{"scope not an object", `{"scope":[]}`, "BAD_FILTER"},
		{"scope with an empty list", `{"scope":{"accounts":[]}}`, "BAD_FILTER"},
		{"scope with a repeated key", `{"scope":{"hold":true,"hold":false}}`, "BAD_FILTER"},
		{"scope with a field in another case", `{"scope":{"Hold":true}}`, "BAD_FILTER"},
		{"scope with a lone surrogate", `{"scope":{"accounts":["\ud800"]}}`, "BAD_FILTER"},
		{"scope with null", `{"scope":{"hold":null}}`, "BAD_FILTER"},
		{"scope with -0", `{"scope":{"minAmount":-0}}`, "BAD_FILTER"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := call(t, h, http.MethodPost, "/relay/v1/keys", adminSecret, tt.body)
			if tt.code == "" {
				assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

				return
			}
			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Equal(t, tt.code, errCode(t, rec), rec.Body.String())
		})
	}
}

func TestKeyBodyIsBounded(t *testing.T) {
	h := adminRelay(t).APIHandler()
	ids := make([]string, 0, maxBodyBytes/8)
	for len(ids) < cap(ids) {
		ids = append(ids, `"acc-0"`)
	}
	body := `{"scope":{"accounts":[` + strings.Join(ids, ",") + `]}}`
	require.Greater(t, len(body), maxBodyBytes)
	rec := call(t, h, http.MethodPost, "/relay/v1/keys", adminSecret, body)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "BAD_REQUEST", errCode(t, rec))
}

func FuzzKeyBody(f *testing.F) {
	for _, s := range []string{
		`{}`, `{"name":"x","scope":{"accounts":["a"],"mcc":[1,[2,3]]},"maxTargets":3,"expiresAt":null}`,
		`{"scope":{"hold":true},"SCOPE":null}`, `{"name":"\ud800"}`, `[`, `{"scope":{"accounts":[]}}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		fields, err := readKeyFields(data)
		if err != nil {
			if !strings.Contains(err.Error(), "relay: bad") {
				t.Fatalf("error %q wraps neither a body nor a filter error", err)
			}

			return
		}
		if fields.scope != nil {
			if err := fields.scope.Validate(); err != nil {
				t.Fatalf("a scope that was read does not validate: %v", err)
			}
			again, err := json.Marshal(*fields.scope)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parseFilter(again); err != nil {
				t.Fatalf("a scope that was read does not read back: %v", err)
			}
		}
		if fields.maxTargets != nil && (*fields.maxTargets < 1 || *fields.maxTargets > maxKeyTargets) {
			t.Fatalf("maxTargets %d was read", *fields.maxTargets)
		}
	})
}
