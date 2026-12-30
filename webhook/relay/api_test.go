package relay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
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
	assert.JSONEq(t, `{"protocol":"relay/1","features":["pull"]}`, rec.Body.String())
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
		{http.MethodPost, "/relay/v1/nothing"},
		{http.MethodPatch, "/relay/v1/keys/zzzzzzzzzz"},
		{http.MethodDelete, "/relay/v1/keys/zzzzzzzzzz"},
		{http.MethodGet, "/relay/v1/keys/"},
		{http.MethodGet, "/relay/v1/targets/"},
		{http.MethodDelete, "/relay/v1/targets/abc"},
		{http.MethodPatch, "/relay/v1/targets/abc"},
		{http.MethodGet, "/personal/statement/0/0"},
		{http.MethodGet, "/relay/v1/keys/abcdefgh23/more"},
		{http.MethodGet, "/relay/v2/info"},
	} {
		rec := call(t, h, tc.method, tc.path, adminSecret, "{}")
		assert.Equal(t, http.StatusNotFound, rec.Code, "%s %s", tc.method, tc.path)
		assert.Equal(t, "NOT_FOUND", errCode(t, rec))
	}
}

func TestOtherMethodsAre405(t *testing.T) {
	h := adminRelay(t).APIHandler()
	for path, allow := range map[string]string{
		"/relay/v1/info":            "GET",
		"/relay/v1/whoami":          "GET",
		"/relay/v1/keys":            "GET, POST",
		"/relay/v1/keys/abcdefgh23": "PATCH, DELETE",
		"/personal/webhook":         "POST",
		"/personal/client-info":     "GET",
		"/relay/v1/targets":         "GET, POST",
		"/relay/v1/events/next":     "GET",
		"/relay/v1/targets/abc":     "PATCH, DELETE",
	} {
		for _, method := range []string{
			http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
			http.MethodDelete, http.MethodOptions, "OTHER",
		} {
			if slices.Contains(strings.Split(allow, ", "), method) {
				continue
			}
			// Without a credential: the method is refused first.
			rec := call(t, h, method, path, "", "")
			assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, "%s %s", method, path)
			assert.Equal(t, allow, rec.Header().Get("Allow"), "%s %s", method, path)
			assert.Equal(t, "METHOD_NOT_ALLOWED", errCode(t, rec), "%s %s", method, path)
		}
	}
	rec := call(t, h, http.MethodPost, "/bank/sync", "", "")
	assert.Equal(t, http.StatusNotFound, rec.Code, "/bank/* stays 404 for every method")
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
	require.Equal(t, http.StatusNoContent, rec.Code)
	assert.Empty(t, rec.Body.String())
	assert.Empty(t, rec.Header().Get("Content-Type"))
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
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "TOO_MANY_KEYS", errCode(t, rec))
}

func TestFailedSaveOverHTTPIs500(t *testing.T) {
	r := newAPIRelay(t, APIOptions{
		AdminSecret: NewSecret(adminSecret), StateFile: filepath.Join(t.TempDir(), "state.json"),
	})
	h := r.APIHandler()
	issued, err := r.IssueKey(context.Background(), KeyRequest{})
	require.NoError(t, err)
	r.api.write = func(string, []byte) error { return errors.New("disk full") }
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/relay/v1/keys"},
		{http.MethodPatch, "/relay/v1/keys/" + issued.Info.ID},
		{http.MethodDelete, "/relay/v1/keys/" + issued.Info.ID},
	} {
		rec := call(t, h, tc.method, tc.path, adminSecret, `{"name":"x"}`)
		assert.Equal(t, http.StatusInternalServerError, rec.Code, tc.method)
		assert.Equal(t, "INTERNAL_ERROR", errCode(t, rec), tc.method)
		assert.NotContains(t, rec.Body.String(), "disk full", tc.method)
	}
}

// The bounds of name and expiresAt are the same in POST and PATCH.
func TestNameAndExpiryBounds(t *testing.T) {
	r := adminRelay(t)
	h := r.APIHandler()
	issued, err := r.IssueKey(context.Background(), KeyRequest{})
	require.NoError(t, err)
	for _, tt := range []struct {
		name, body string
		want       int
	}{
		{"name of 256 bytes", `{"name":"` + strings.Repeat("a", 256) + `"}`, http.StatusOK},
		{"name of 257 bytes", `{"name":"` + strings.Repeat("a", 257) + `"}`, http.StatusBadRequest},
		{"name of 128 two-byte letters", `{"name":"` + strings.Repeat("ї", 128) + `"}`, http.StatusOK},
		{"name of 129 two-byte letters", `{"name":"` + strings.Repeat("ї", 129) + `"}`, http.StatusBadRequest},
		{"the latest expiry", `{"expiresAt":253402207200}`, http.StatusOK},
		{"first second of 10000", `{"expiresAt":253402300800}`, http.StatusBadRequest},
		{"largest int64", `{"expiresAt":9223372036854775807}`, http.StatusBadRequest},
	} {
		for method, path := range map[string]string{
			http.MethodPost: "/relay/v1/keys", http.MethodPatch: "/relay/v1/keys/" + issued.Info.ID,
		} {
			rec := call(t, h, method, path, adminSecret, tt.body)
			assert.Equal(t, tt.want, rec.Code, "%s %s", method, tt.name)
			if tt.want != http.StatusOK {
				assert.Equal(t, "BAD_REQUEST", errCode(t, rec), "%s %s", method, tt.name)
			}
		}
	}

	ctx := context.Background()
	for _, name := range []string{strings.Repeat("a", 257), "\xff"} {
		_, err := r.IssueKey(ctx, KeyRequest{Name: name})
		require.ErrorIs(t, err, ErrInvalidKeyRequest)
		_, err = r.UpdateKey(ctx, issued.Info.ID, KeyUpdate{Name: &name})
		require.ErrorIs(t, err, ErrInvalidKeyRequest)
	}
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

// The errText quotes an unknown field's name as a JSON string
// (RFC 8259, section 7), cut to 64 characters, with the characters that are
// not drawn as themselves (the set of banktext.IsHidden: DEL, the C1
// controls, zero-width and bidirectional controls and others) written as
// \u escapes too.
func TestUnknownFieldNameIsQuotedAsJSON(t *testing.T) {
	r, err := New(Options{
		Accounts: []string{"jar"}, Targets: []Target{{URL: "https://static.example/"}},
		API: &APIOptions{IngressURL: "https://relay.example/mono/hook", AdminSecret: NewSecret(adminSecret)},
	})
	require.NoError(t, err)
	h := r.APIHandler()
	issued, err := r.IssueKey(context.Background(), KeyRequest{Name: "bot"})
	require.NoError(t, err)
	require.Len(t, r.Targets(), 1)
	patchTarget := pathTargets + "/" + r.Targets()[0].ID
	for _, tt := range []struct {
		test, name string // name as it is in the request's JSON
		want       string
	}{
		{"plain", `Admin`, `"Admin"`},
		{"empty", ``, `""`},
		{"quote and control character", `a\"b\u0001`, `"a\"b\u0001"`},
		{"backslash", `a\\b`, `"a\\b"`},
		{"short escapes", `\b\f\n\r\t`, `"\b\f\n\r\t"`},
		{"last control character", `\u001F`, `"\u001f"`},
		{"not escaped by HTML rules", `<a>&'/`, `"<a>&'/"`},
		{"DEL and a zero width space", "\u007f\u200b", `"\u007f\u200b"`},
		{"C1 controls and a no-break space", "\u0080\u0085\u009f\u00a0", `"\u0080\u0085\u009f` + "\u00a0\""},
		{"zero width, bidirectional and byte order marks", "a\u200b\u202e\ufeffb", `"a\u200b\u202e\ufeffb"`},
		{"the same as JSON escapes in the request", `a\u200b\u202e\ufeffb`, `"a\u200b\u202e\ufeffb"`},
		{"a tag character as a surrogate pair of the request", `a\udb40\udc01b`, `"a\udb40\udc01b"`},
		{"a tag character as it is", "a\U000e0001b", `"a\udb40\udc01b"`},
		{"C1 controls as JSON escapes", `\u0080\u0085\u009f`, `"\u0080\u0085\u009f"`},
		{"line and paragraph separators", "\u2028\u2029", `"\u2028\u2029"`},
		{"Cyrillic and emoji", `жук 🐞`, `"жук 🐞"`},
		{"64 letters", strings.Repeat("ж", 64), `"` + strings.Repeat("ж", 64) + `"`},
		{"40 letters of two bytes", strings.Repeat("ж", 40), `"` + strings.Repeat("ж", 40) + `"`},
		{"65 characters", strings.Repeat("ж", 64) + "x", `"` + strings.Repeat("ж", 64) + `"`},
		{"cut before escaping", strings.Repeat(`\u0001`, 65), `"` + strings.Repeat(`\u0001`, 64) + `"`},
		{"cut before escaping hidden characters", strings.Repeat("\u200b", 65), `"` + strings.Repeat(`\u200b`, 64) + `"`},
	} {
		member := `{"` + tt.name + `":1}`
		for _, req := range []struct{ method, path, body, code string }{
			{http.MethodPost, "/relay/v1/keys", member, "BAD_REQUEST"},
			{http.MethodPatch, "/relay/v1/keys/" + issued.Info.ID, member, "BAD_REQUEST"},
			{http.MethodPost, "/relay/v1/keys", `{"scope":` + member + `}`, "BAD_FILTER"},
			{http.MethodPost, pathWebhook, member, "BAD_REQUEST"},
			{http.MethodPost, pathTargets, member, "BAD_REQUEST"},
			{http.MethodPost, pathTargets, `{"filter":` + member + `}`, "BAD_FILTER"},
			{http.MethodPatch, patchTarget, member, "BAD_REQUEST"},
			{http.MethodPatch, patchTarget, `{"filter":` + member + `}`, "BAD_FILTER"},
		} {
			t.Run(tt.test+" "+req.method+" "+req.path+" "+req.code, func(t *testing.T) {
				rec := call(t, h, req.method, req.path, adminSecret, req.body)
				assert.Equal(t, http.StatusBadRequest, rec.Code)
				assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
				assert.Equal(t, req.code, errCode(t, rec))
				var e struct{ ErrText string }
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &e))
				assert.Equal(t, "unknown field "+tt.want, e.ErrText)
			})
		}
	}
}

// errText has no text of the package's Go errors in front.
func TestErrorTextsHaveNoPrefix(t *testing.T) {
	r := adminRelay(t)
	fakeTargets(t, r)
	h := r.APIHandler()
	key := issueForTarget(t, r, 2)
	id, _ := parseKey(key)
	for _, path := range []string{"1", "2"} {
		require.Equal(t, http.StatusOK, call(t, h, http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://t.example/`+path+`"}`).Code)
	}
	for _, tt := range []struct{ method, path, body, code, want string }{
		{http.MethodPost, "/relay/v1/keys", `[]`, "BAD_REQUEST", "the body must be a JSON object"},
		{http.MethodPost, "/relay/v1/keys", `{"maxTargets":0}`, "BAD_REQUEST", `the field "maxTargets" must be an integer from 1 to 2147483647`},
		{
			http.MethodPost, "/relay/v1/keys", `{"name":"` + strings.Repeat("x", 257) + `"}`, "BAD_REQUEST",
			"name must be at most 256 bytes of valid UTF-8",
		},
		{http.MethodPost, "/relay/v1/keys", `{"expiresAt":1}`, "BAD_REQUEST", "expiresAt must be in the future"},
		{http.MethodPatch, "/relay/v1/keys/" + id, `{"expiresAt":1}`, "BAD_REQUEST", "expiresAt must be in the future"},
		{
			http.MethodPatch, "/relay/v1/keys/" + id, `{"maxTargets":1}`, "BAD_REQUEST",
			"maxTargets is less than the targets the key has; remove some first",
		},
		{
			http.MethodPost, "/relay/v1/keys", `{"scope":{"accounts":[]}}`, "BAD_FILTER",
			`the field "accounts" must have at least one value (leave it out to match all)`,
		},
		{http.MethodPost, "/relay/v1/keys", `{"relay: bad filter: ":1}`, "BAD_REQUEST", `unknown field "relay: bad filter: "`},
		{http.MethodPost, pathWebhook, `{"webHookUrl":"no"}`, "BAD_REQUEST", "it must be an absolute URL with a host"},
		{http.MethodPost, pathWebhook, `{"webHookUrl":"https://a.example/a b"}`, "BAD_REQUEST", "it contains whitespace"},
		{http.MethodPost, pathWebhook, `{"webHookUrl":"http://a.example/"}`, "TARGET_ADDRESS_FORBIDDEN", "it must be https"},
		{
			http.MethodPost, pathTargets, `{"url":"https://a.example:80/"}`, "TARGET_ADDRESS_FORBIDDEN",
			"the port must be 443 or from 1025 to 65535",
		},
	} {
		rec := call(t, h, tt.method, tt.path, adminSecret, tt.body)
		assert.Equal(t, tt.code, errCode(t, rec), tt.body)
		var e struct{ ErrText string }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &e))
		assert.Equal(t, tt.want, e.ErrText)
	}
	require.Equal(t, http.StatusOK, call(t, h, http.MethodPatch, "/relay/v1/keys/"+id, adminSecret, `{"maxTargets":2}`).Code,
		"as many as are in use")
}

// Over the maximum the text has the maximum, however large the value is.
func TestExpiresAtOverTheMaximum(t *testing.T) {
	h := adminRelay(t).APIHandler()
	const atMost = "expiresAt must be at most 253402207200"
	for value, want := range map[string]string{
		"253402207200":        "",
		"253402207201":        atMost,
		"253402300799":        atMost,
		"9223372036854775000": atMost,
		"9223372036854775807": atMost,
		"1":                   "expiresAt must be in the future",
	} {
		rec := call(t, h, http.MethodPost, "/relay/v1/keys", adminSecret, `{"expiresAt":`+value+`}`)
		if want == "" {
			assert.Equal(t, http.StatusOK, rec.Code, value)

			continue
		}
		assert.Equal(t, http.StatusBadRequest, rec.Code, value)
		assert.JSONEq(t, `{"errCode":"BAD_REQUEST","errText":"`+want+`"}`, rec.Body.String(), value)
	}
}

// A body that ends before its length or its last chunk, or whose chunks are
// broken, is answered 408 as one that is too slow; one that is too long
// stays 400. OnError hears of none of them.
func TestBodyThatDoesNotArriveWholeIs408(t *testing.T) {
	r, err := New(Options{
		AnyAccount: true,
		OnError:    func(err error) { t.Errorf("reported: %v", err) },
		API:        &APIOptions{IngressURL: "https://relay.example/mono/hook", AdminSecret: NewSecret(adminSecret)},
	})
	require.NoError(t, err)
	srv := httptest.NewServer(r.APIHandler())
	defer srv.Close()
	const cut = `{"errCode":"BAD_REQUEST","errText":"the body did not arrive whole"}`
	for _, tt := range []struct {
		name, header, body string
		status             int
		want               string
	}{
		{"fewer bytes than the length", "Content-Length: 20", `{"name":"x"`, 408, cut},
		{"no last chunk", "Transfer-Encoding: chunked", "2\r\n{}\r\n", 408, cut},
		{"a chunk cut off", "Transfer-Encoding: chunked", "10\r\n{", 408, cut},
		{"a chunk size that is not a number", "Transfer-Encoding: chunked", "zz\r\n{}\r\n0\r\n\r\n", 408, cut},
		{
			"too long", "Content-Length: 65537", strings.Repeat(" ", 65537), 400,
			`{"errCode":"BAD_REQUEST","errText":"the body is larger than 65536 bytes"}`,
		},
	} {
		for _, endpoint := range []string{"POST /relay/v1/keys", "POST " + pathTargets} {
			t.Run(tt.name+" "+endpoint, func(t *testing.T) {
				conn, err := net.Dial("tcp", srv.Listener.Addr().String())
				require.NoError(t, err)
				defer func() { _ = conn.Close() }()
				_, err = io.WriteString(conn, endpoint+" HTTP/1.1\r\nHost: relay.example\r\nX-Token: "+adminSecret+
					"\r\n"+tt.header+"\r\n\r\n"+tt.body)
				require.NoError(t, err)
				tcp, ok := conn.(*net.TCPConn)
				require.True(t, ok)
				require.NoError(t, tcp.CloseWrite())
				resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
				require.NoError(t, err)
				defer func() { _ = resp.Body.Close() }()
				got, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				assert.Equal(t, tt.status, resp.StatusCode)
				assert.JSONEq(t, tt.want, string(got))
			})
		}
	}
}
