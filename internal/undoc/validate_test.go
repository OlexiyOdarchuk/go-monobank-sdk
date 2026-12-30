package undoc_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// decode reads a payload into maps, keeping numbers as written.
func decode(t *testing.T, payload []byte) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	var m map[string]any
	require.NoError(t, dec.Decode(&m))

	return m
}

func encode(t *testing.T, m map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	require.NoError(t, err)

	return b
}

func sub(m map[string]any, key string) map[string]any {
	v, _ := m[key].(map[string]any)

	return v
}

func deepShape(n int) any {
	var v any = "string"
	for range n {
		v = map[string]any{"a": v}
	}

	return v
}

// Every field outside the vocabulary makes the whole report invalid, and
// the error names the field, never its value.
func TestValidate_RejectsEachField(t *testing.T) {
	base := snapshotReports()["unknown-value"].JSON()
	require.NoError(t, undoc.Validate(base, vocab))
	set := func(key string, v any) func(map[string]any) {
		return func(m map[string]any) { m[key] = v }
	}
	in := func(obj, key string, v any) func(map[string]any) {
		return func(m map[string]any) { sub(m, obj)[key] = v }
	}
	del := func(obj, key string) func(map[string]any) {
		return func(m map[string]any) {
			if obj == "" {
				delete(m, key)
			} else {
				delete(sub(m, obj), key)
			}
		}
	}
	cases := []struct {
		field  string
		mutate func(map[string]any)
	}{
		{"v", set("v", 2)},
		{"v", set("v", "1")},
		{"v", set("v", json.Number("1.0"))},
		{"sdk", set("sdk", "monobank-rs 1.0.0")},
		{"sdk", set("sdk", "go-monobank-sdk v2.4.0")},
		{"sdk", set("sdk", "go-monobank-sdk (devel)")},
		{"sdk", set("sdk", "go-monobank-sdk 2.4")},
		{"sdk", set("sdk", "go-monobank-sdk 2.4.0-rc.1")},
		{"sdk", set("sdk", "go-monobank-sdk 2.4.1-0.20261218101010-abcdefabcdef")},
		{"sdk", set("sdk", "go-monobank-sdk 2.4.0+dirty")},
		{"sdk", set("sdk", "go-monobank-sdk 02.4.0")},
		{"sdk", set("sdk", "go-monobank-sdk 2.4.0 IvanPetrenko")},
		{"sdk", set("sdk", "go-monobank-sdk 0.0.0")},
		{"sdk", set("sdk", "go-monobank-sdk 2.4.10000")},
		{"platform", in("platform", "os", "haiku")},
		{"platform", in("platform", "arch", "x86_64")},
		{"platform", in("platform", "host", "leak.example.com")},
		{"platform", del("platform", "os")},
		{"date", set("date", "18.12.2026")},
		{"date", set("date", "2026-13-01")},
		{"date", set("date", "2026-12-18T10:00:00Z")},
		{"kind", set("kind", "unparsed-event")},
		{"kind", set("kind", "Unknown-Value")},
		{"where", set("where", "GET /personal/client-info/kKGVoZuHWzqVoZuH")},
		{"where", set("where", "webhook:personal")},
		{"where", set("where", "GET /personal/client-info ")},
		{"options", set("options", []any{"proxy"})},
		{"options", set("options", []any{"retry", "retry"})},
		{"options", set("options", []any{"retry", "rate-limiter"})},
		{"options", set("options", "retry")},
		{"request", set("request", nil)},
		{"request", in("request", "client", "monobank")},
		{"request", in("request", "query", []any{"IvanPetrenko"})},
		{"request", in("request", "query", []any{"to", "from"})},
		{"request", in("request", "body", map[string]any{"IvanPetrenko!": "string"})},
		{"request", in("request", "body", map[string]any{"id": "kKGVoZuHWzqVoZuH"})},
		{"request", in("request", "body", []any{"string", "string"})},
		{"request", in("request", "body", "bool")},
		{"request", in("request", "body", json.Number("5"))},
		{"request", in("request", "attempt", 0)},
		{"request", in("request", "attempt", 101)},
		{"request", in("request", "attempt", 1.5)},
		{"request", in("request", "token", "x")},
		{"webhook", set("webhook", map[string]any{"signature": "valid", "answer": 200})},
		{"response", in("response", "status", 99)},
		{"response", in("response", "status", 600)},
		{"response", in("response", "status", nil)},
		{"response", in("response", "contentType", "application/x-leak")},
		{"response", in("response", "contentType", "")},
		{"response", in("response", "headers", []any{"X-Leak"})},
		{"response", in("response", "headers", []any{"Date", "Content-Type"})},
		{"response", in("response", "otherHeaders", -1)},
		{"response", in("response", "rateLimitHeaders", "false")},
		{"response", in("response", "retryAfter", 1)},
		{"response", in("response", "bodyCut", nil)},
		{"response", in("response", "body", map[string]any{"a b": "string"})},
		{"response", in("response", "body", map[string]any{"?": "strings"})},
		{"response", in("response", "body", map[string]any{"?": "string|integer"})},
		{"response", in("response", "body", map[string]any{"?": "string|string"})},
		{"response", in("response", "body", map[string]any{"?": ""})},
		{"response", in("response", "body", deepShape(40))},
		{"response", in("response", "url", "https://leak.example.com")},
		{"response", set("response", nil)},
		{"expected", in("expected", "path", "accounts.?")},
		{"expected", in("expected", "path", "Петро.type")},
		{"expected", in("expected", "path", "accounts..type")},
		{"expected", in("expected", "path", "accounts[].type.?")},
		{"expected", in("expected", "path", "accounts[] .type")},
		{"expected", in("expected", "path", strings.Repeat("a", 65))},
		{"expected", in("expected", "type", "bool")},
		{"expected", in("expected", "type", "integer|string")},
		{"expected", in("expected", "type", "integer")},
		{"expected", in("expected", "enum", false)},
		{"expected", del("expected", "enum")},
		{"expected", in("expected", "value", "newCard")},
		{"got", in("got", "type", "text")},
		{"got", in("got", "value", "Петренко")},
		{"got", in("got", "value", "987654321")},
		{"got", in("got", "value", "a b")},
		{"got", in("got", "value", "")},
		{"got", in("got", "value", "newCard")},
		{"got", del("got", "class")},
		{"got", del("got", "length")},
		{"got", in("got", "class", "IvanPetrenko")},
		{"got", in("got", "length", 65)},
		{"got", in("got", "length", -1)},
		{"action", set("action", "ignored")},
		{"action", set("action", "answered-200-to-OnUnparsed")},
		{"payload", set("token", "x")},
		{"payload", del("", "date")},
	}
	for _, tc := range cases {
		m := decode(t, base)
		tc.mutate(m)
		p := encode(t, m)
		err := undoc.Validate(p, vocab)
		require.ErrorIs(t, err, undoc.ErrInvalid, "%s: %s", tc.field, p)
		assert.True(t, strings.HasPrefix(err.Error(), undoc.ErrInvalid.Error()+": "+tc.field+": "), "%s: %v", tc.field, err)
		for _, mk := range markers {
			assert.NotContains(t, err.Error(), mk)
		}
	}

	// The same for the parts only other kinds and webhooks have.
	webhook := undoc.SeenParts{
		Answer: 200, BodyType: reflect.TypeFor[event](),
		Body: []byte(`{"type":"StatementItem","data":{"statementItem":{"amount":"x"}}}`),
	}
	wb := registry().Build(testEnv, undoc.Unparsed, undoc.WebhookStatement, undoc.Answered200ToOnUnparsed, webhook, nil, nil).JSON()
	require.NoError(t, undoc.Validate(wb, vocab))
	unparsed := snapshotReports()["unparsed"].JSON()
	newField := snapshotReports()["new-field"].JSON()
	for _, tc := range []struct {
		field   string
		payload []byte
		mutate  func(map[string]any)
	}{
		{"request", wb, set("request", map[string]any{"client": "personal", "query": []any{}, "body": nil, "attempt": 1})},
		{"webhook", wb, set("webhook", nil)},
		{"webhook", wb, in("webhook", "signature", "none")},
		{"webhook", wb, in("webhook", "answer", 201)},
		{"response", wb, in("response", "status", 200)},
		{"action", wb, set("action", "returned-decode-error")},
		{"webhook", wb, in("webhook", "answer", 400)},
		{"action", wb, set("action", "answered-200-to-OnUnknownType")},
		{"action", wb, set("kind", "unexpected-status")},
		{"action", base, set("action", "returned-api-error")},
		{"action", newField, set("action", "returned-decode-error")},
		{"date", base, set("date", "2099-01-01")},
		{"date", base, set("date", "2025-12-31")},
		{"got", unparsed, in("got", "value", "newCard")},
		{"got", unparsed, in("got", "class", "camelCase")},
		{"expected", unparsed, in("expected", "path", "[].?")},
		{"expected", newField, in("expected", "path", "accounts[]")},
		{"expected", newField, in("expected", "path", "?.id")},
		{"expected", newField, in("expected", "type", "array")},
		{"expected", newField, in("expected", "path", "")},
	} {
		m := decode(t, tc.payload)
		tc.mutate(m)
		err := undoc.Validate(encode(t, m), vocab)
		require.ErrorIs(t, err, undoc.ErrInvalid, tc.field)
		assert.True(t, strings.HasPrefix(err.Error(), undoc.ErrInvalid.Error()+": "+tc.field+": "), "%s: %v", tc.field, err)
	}

	// Escapes and whitespace the writer never writes.
	for _, p := range [][]byte{
		bytes.Replace(base, []byte(`"kind":"unknown-value"`), []byte(`"kind":"unknown\u002dvalue"`), 1),
		bytes.Replace(base, []byte(`"kind":`), []byte(`"ki\u006ed":`), 1),
		bytes.Replace(base, []byte(`{"v":1`), []byte(`{ "v":1`), 1),
		append(append([]byte{}, base...), '\n'),
	} {
		require.NotEqual(t, base, p)
		err := undoc.Validate(p, vocab)
		require.ErrorIs(t, err, undoc.ErrInvalid, "%s", p)
		assert.Contains(t, err.Error(), ": payload: ")
	}

	// Not an object, data after it, longer than 16 KiB, a where outside
	// an empty set.
	for _, p := range [][]byte{
		[]byte(`[]`), []byte(`null`), append(append([]byte{}, base...), base...),
		append(append([]byte{}, base...), bytes.Repeat([]byte(" "), undoc.MaxPayload)...),
	} {
		require.ErrorIs(t, undoc.Validate(p, vocab), undoc.ErrInvalid)
	}
	require.ErrorIs(t, undoc.Validate(base, undoc.VocabOf(undoc.WhereSet{}, vocab.Names())), undoc.ErrInvalid)
	require.ErrorIs(t, undoc.Validate(base, undoc.VocabOf(
		undoc.NewWhereSet("GET /personal/statement/{account}/{from}/{to}"), vocab.Names(),
	)), undoc.ErrInvalid)
	// Names spelled otherwise than the models spell them.
	require.ErrorIs(t, undoc.Validate(base, undoc.VocabOf(allowed, undoc.Names{})), undoc.ErrInvalid)
	m := decode(t, base)
	sub(m, "expected")["path"] = "Accounts[].type"
	require.ErrorIs(t, undoc.Validate(encode(t, m), vocab), undoc.ErrInvalid)
}
