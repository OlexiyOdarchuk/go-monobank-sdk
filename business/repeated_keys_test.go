package business

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A key that comes twice anywhere makes the event unreadable, also one the
// SDK does not read. Names are exact here, as the body is read by them.
func TestUnparsedWebhook_repeatedKeyAnywhere(t *testing.T) {
	for name, tc := range map[string]struct{ from, to, reason string }{
		"version":              {`"version":1`, `"version":1,"version":1`, "version: duplicate field"},
		"payment":              {`"version":1`, `"payment":{},"version":1`, "payment: duplicate field"},
		"status":               {`"id":"pay"`, `"id":"pay","status":"DONE"`, "payment.status: duplicate field"},
		"ultimateDebit.name":   {`{"name":"PRIVATE"}`, `{"name":"PRIVATE","name":"PRIVATE"}`, "payment.ultimateDebit.name: duplicate field"},
		"new key":              {`"version":1`, `"PRIVATE":1,"PRIVATE":2,"version":1`, "the body has a key twice"},
		"new key of payment":   {`"id":"pay"`, `"id":"pay","PRIVATE":1,"PRIVATE":2`, "the body has a key twice"},
		"new object in a list": {`"id":"pay"`, `"id":"pay","n":[{"a":{"PRIVATE":1,"PRIVATE":1}}]`, "the body has a key twice"},
		"new, by an escape":    {`"id":"pay"`, `"id":"pay","nn":1,"\u006en":2`, "the body has a key twice"},
		// The model's first fault is still named first.
		"with a wrong type": {`"id":"pay"`, `"id":7,"n":1,"n":1`, "payment.id: expected a string, got an integer"},
	} {
		body := whReplace(t, tc.from, tc.to)
		u := whRefused(t, body)
		assert.Equal(t, tc.reason, u.Reason, name)
		assert.Equal(t, body, string(u.Body), name)
		assert.NotContains(t, u.Message(), "PRIVATE", name)
	}
	for _, to := range []string{
		`"id":"pay","ID":"x","Status":"x"`,
		`"id":"pay","n":[{"id":1},{"id":1,"in":{"id":1}}],"N":1`,
	} {
		assert.Equal(t, "pay", whRead(t, whReplace(t, `"id":"pay"`, to)).ID, to)
	}
}

// The keys of a body nested deeper than encoding/json reads are not all
// compared, so it is not read as a payment.
func TestUnparsedWebhook_tooDeep(t *testing.T) {
	deep := func(n int) string { return strings.Replace(whPayment, `"version":1`, `"version":`+whDeepArray(n), 1) }
	assert.Equal(t, "pay", whRead(t, deep(maxJSONDepth-1)).ID)
	assert.Equal(t, "the body is nested deeper than the decoder reads", whRefused(t, deep(maxJSONDepth)).Reason)
}

func TestWebhookHandler_repeatedKeyIsUnparsed(t *testing.T) {
	dedup := NewMemoryDeduper(8)
	run := newRun(t, func(o *WebhookHandlerOptions) { o.Dedup = dedup })
	body := whReplace(t, `"version":1`, `"version":1,"version":1`)
	post := func(change func(http.Header)) int {
		r := run.request(t, body)
		change(r.Header)

		return run.send(r).Code
	}

	assert.Equal(t, http.StatusUnauthorized, post(func(h http.Header) { h.Set("X-Bank-Signature", strings.Repeat("0", 64)) }))
	assert.Empty(t, run.unparsed)
	assert.Zero(t, dedup.Len(), "no trace without the bank's signature")

	assert.Equal(t, http.StatusOK, post(func(http.Header) {}))
	assert.Empty(t, run.events)
	require.Len(t, run.unparsed, 1)
	assert.Equal(t, "version: duplicate field", run.unparsed[0].Reason)
	assert.True(t, dedup.Has(run.unparsed[0].DedupKey()))
}
