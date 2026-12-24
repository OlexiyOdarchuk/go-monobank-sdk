package relay

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// sink is where the targets of a relay under test deliver to: it answers
// the relay's check of a new target and keeps the events it is sent.
type sink struct {
	mu     sync.Mutex
	bodies []string
}

func (s *sink) install(t *testing.T, r *Relay) {
	t.Helper()
	c := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			b, err := io.ReadAll(req.Body)
			assert.NoError(t, err)
			s.mu.Lock()
			s.bodies = append(s.bodies, string(b))
			s.mu.Unlock()
		}

		return answer(200, "", nil), nil
	})}
	r.api.strictClient = c
	r.api.privilegedClient = c
}

func (s *sink) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]string(nil), s.bodies...)
}

// #404: a program registers with a relay through personal.Client and a
// filter, and gets only the events that pass it. The relay is the real
// handler, the client the real SDK client.
func TestSDKRegistersWithAFilterAndGetsOnlyMatchingEvents(t *testing.T) {
	r := adminRelay(t)
	events := &sink{}
	events.install(t, r)
	key := issueForTarget(t, r, 1)
	srv := httptest.NewTLSServer(r.APIHandler())
	defer srv.Close()
	c := personal.New(key, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
	defer c.Close()

	minAmount := int64(100)
	filter, err := json.Marshal(Filter{Direction: Credit, MinAmount: &minAmount})
	require.NoError(t, err)
	require.NoError(t, c.SetWebHookWithFilter(t.Context(), "https://tickets.example/hook", filter))

	rec := call(t, r.APIHandler(), http.MethodGet, pathTargets, key, "")
	var list struct{ Targets []targetAnswer }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Targets, 1)
	assert.Equal(t, Credit, list.Targets[0].Filter.Direction)
	require.NotNil(t, list.Targets[0].Filter.MinAmount)
	assert.EqualValues(t, 100, *list.Targets[0].Filter.MinAmount)

	for _, ev := range []struct {
		id     string
		amount int64
	}{
		{"in-big", 500},
		{"out-big", -500},
		{"in-small", 50},
		{"in-exact", 100},
	} {
		require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("jar", ev.id, ev.amount))))
	}
	// Shutdown drains the queue, so what the sink has is all it will get.
	shutdownNow(t, r)

	got := events.got()
	require.Len(t, got, 2, "only the credits of at least 100 pass: %v", got)
	assert.Contains(t, got[0]+got[1], `"id":"in-big"`)
	assert.Contains(t, got[0]+got[1], `"id":"in-exact"`)
}

// Registering without a filter still gets every event of the key's scope:
// the call that sends none is not changed.
func TestSDKRegistersWithoutAFilterGetsEveryEvent(t *testing.T) {
	r := adminRelay(t)
	events := &sink{}
	events.install(t, r)
	key := issueForTarget(t, r, 1)
	srv := httptest.NewTLSServer(r.APIHandler())
	defer srv.Close()
	c := personal.New(key, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
	defer c.Close()

	require.NoError(t, c.SetWebHook(t.Context(), "https://tickets.example/hook"))
	require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("jar", "in", 500))))
	require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("jar", "out", -500))))
	shutdownNow(t, r)

	assert.Len(t, events.got(), 2)
}

// A filter with every field the protocol has, marshaled from Filter, is
// accepted by the relay and kept as it was sent.
func TestSDKFilterWithEveryFieldSurvivesTheRelay(t *testing.T) {
	r := adminRelay(t)
	(&sink{}).install(t, r)
	key := issueForTarget(t, r, 1)
	srv := httptest.NewTLSServer(r.APIHandler())
	defer srv.Close()
	c := personal.New(key, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
	defer c.Close()

	minAmount, maxAmount, hold := int64(100), int64(100_000), false
	want := Filter{
		Accounts:      []string{"jar"},
		Direction:     Debit,
		MinAmount:     &minAmount,
		MaxAmount:     &maxAmount,
		CurrencyCodes: []currency.Code{currency.UAH, currency.USD},
		MCC:           []MCCRange{{From: 5411, To: 5411}, {From: 5811, To: 5814}},
		Categories:    []mcc.Category{mcc.CategoryGroceries},
		Hold:          &hold,
	}
	filter, err := json.Marshal(want)
	require.NoError(t, err)
	require.NoError(t, c.SetWebHookWithFilter(t.Context(), "https://tickets.example/hook", filter))

	rec := call(t, r.APIHandler(), http.MethodGet, pathTargets, key, "")
	var list struct{ Targets []targetAnswer }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Targets, 1)
	got, err := json.Marshal(list.Targets[0].Filter)
	require.NoError(t, err)
	assert.JSONEq(t, string(filter), string(got))
}

// A filter the relay does not accept, or one outside the key's scope, is
// refused with the relay's answer, and no target is added.
func TestSDKFilterRefusedByTheRelay(t *testing.T) {
	r := adminRelay(t)
	(&sink{}).install(t, r)
	key := issueForTarget(t, r, 1) // the scope is the account "jar"
	srv := httptest.NewTLSServer(r.APIHandler())
	defer srv.Close()
	c := personal.New(key, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
	defer c.Close()

	for name, tc := range map[string]struct {
		filter string
		status int
		code   string
	}{
		"unknown field":   {`{"unknown":1}`, http.StatusBadRequest, "BAD_FILTER"},
		"empty list":      {`{"accounts":[]}`, http.StatusBadRequest, "BAD_FILTER"},
		"not an object":   {`[1]`, http.StatusBadRequest, "BAD_FILTER"},
		"a string":        {`"credit"`, http.StatusBadRequest, "BAD_FILTER"},
		"outside a scope": {`{"accounts":["other"]}`, http.StatusForbidden, "OUT_OF_SCOPE"},
	} {
		t.Run(name, func(t *testing.T) {
			err := c.SetWebHookWithFilter(t.Context(), "https://tickets.example/hook", json.RawMessage(tc.filter))

			var api *monobank.APIError
			require.ErrorAs(t, err, &api)
			assert.Equal(t, tc.status, api.StatusCode)
			assert.Equal(t, tc.code, api.ErrorCode)
			var body struct{ ErrCode, ErrText string }
			require.NoError(t, json.Unmarshal(api.Body, &body))
			assert.Equal(t, tc.code, body.ErrCode)
			assert.NotEmpty(t, body.ErrText)
			assert.True(t, strings.Contains(err.Error(), tc.code), err.Error())
			assert.Empty(t, r.Targets())
		})
	}
}

// SetWebHook for the address that is registered keeps the filter the relay
// has, so a program that sets its webhook at each start does not widen it.
// To receive every event again the program sends the zero filter, {}.
func TestSDKSameAddressKeepsTheFilterUntilAnEmptyOneIsSent(t *testing.T) {
	r := adminRelay(t)
	(&sink{}).install(t, r)
	key := issueForTarget(t, r, 1)
	srv := httptest.NewTLSServer(r.APIHandler())
	defer srv.Close()
	c := personal.New(key, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
	defer c.Close()
	const uri = "https://tickets.example/hook"
	filterOf := func() Filter {
		t.Helper()
		rec := call(t, r.APIHandler(), http.MethodGet, pathTargets, key, "")
		var list struct{ Targets []targetAnswer }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
		require.Len(t, list.Targets, 1)

		return list.Targets[0].Filter
	}

	require.NoError(t, c.SetWebHookWithFilter(t.Context(), uri, json.RawMessage(`{"direction":"credit"}`)))
	assert.Equal(t, Credit, filterOf().Direction)

	require.NoError(t, c.SetWebHook(t.Context(), uri))
	assert.Equal(t, Credit, filterOf().Direction, "SetWebHook keeps the filter of the same address")

	require.NoError(t, c.SetWebHookWithFilter(t.Context(), uri, json.RawMessage(`{}`)))
	assert.Equal(t, Filter{}, filterOf(), "{} lets every event of the scope through again")
}
