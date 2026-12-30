package relay

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// The files of testdata/interop/go, which the tests of both SDKs read. See
// testdata/interop/README.md for what they hold and how to write new ones.

// interopOut is the directory the two tests below write to; without it
// they are skipped.
const interopOut = "RELAY_INTEROP_OUT"

// interopDeliveries is deliveries.json. Bodies are base64.
type interopDeliveries struct {
	KeyID string `json:"keyId"`
	// PublicKey is in the form of serverPubKey of the bank's /bank/sync.
	PublicKey  string            `json:"publicKey"`
	Deliveries []interopDelivery `json:"deliveries"`
	Pulled     interopPulled     `json:"pulled"`
}

// interopDelivery is one POST as a target got it.
type interopDelivery struct {
	Name string `json:"name"`
	// Parses is whether the SDKs read the body as an event.
	Parses  bool              `json:"parses"`
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers"`
	Body    []byte            `json:"body"`
}

// interopPulled is the answer of GET /relay/v1/events/next.
type interopPulled struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    []byte            `json:"body"`
}

func writeInterop(t *testing.T, name string, v any) {
	t.Helper()
	data, err := json.MarshalIndent(v, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(os.Getenv(interopOut), name), append(data, '\n'), 0o600))
}

func flatHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k, v := range h {
		if k != "Date" {
			out[k] = v[0]
		}
	}

	return out
}

// TestWriteInteropState writes state.json with the relay's own writer. The
// clock is synctest's, so every time in the file is in January 2000 and the
// key with an expiry a day later has expired for every reader.
func TestWriteInteropState(t *testing.T) {
	if os.Getenv(interopOut) == "" {
		t.Skip(interopOut + " is not set")
	}
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.json")
		r, err := New(Options{
			AnyAccount: true,
			Targets:    []Target{{URL: "https://static.example.com/hook"}},
			API: &APIOptions{
				IngressURL: "https://relay.example.com/mono/hook", AdminSecret: NewSecret(adminSecret),
				AccountCheck: &AccountCheck{ClientID: ownerID}, StateFile: path,
			},
		})
		require.NoError(t, err)
		fakeTargets(t, r)
		ctx := t.Context()
		issue := func(k KeyRequest) string {
			issued, err := r.IssueKey(ctx, k)
			require.NoError(t, err)

			return issued.Key.Reveal()
		}
		add := func(owner, url string, slot bool, f *Filter) *target {
			g, _, err := r.api.addTarget(ctx, owner, url, slot, f)
			require.NoError(t, err)

			return g.target
		}
		keyID := func(key string) string {
			id, ok := parseKey(key)
			require.True(t, ok)

			return id
		}
		pause := func(tg *target) {
			_, err := r.api.editTarget(ctx, credential{kind: credAdmin}, tg.id, targetFields{paused: ptr(true)}, false)
			require.NoError(t, err)
		}
		every := Filter{
			Accounts: []string{"account-1", "jar-1"}, Direction: Credit, MinAmount: ptr(int64(0)),
			MaxAmount: ptr(int64(9223372036854775807)), CurrencyCodes: []currency.Code{980, 840},
			MCC:        []MCCRange{{From: 5411, To: 5411}, {From: 5811, To: 5814}},
			Categories: []mcc.Category{mcc.CategoryGroceries, mcc.CategoryRestaurants},
			Hold:       ptr(false),
		}

		// Keys: one with everything set, one with nothing, one that pulls,
		// one that has expired.
		named := issue(KeyRequest{
			Name: `Бот "Донатики" 🥰`, Scope: every, MaxTargets: 3, ExpiresAt: time.Unix(maxExpiry, 0),
		})
		plain := issue(KeyRequest{})
		pulls := issue(KeyRequest{Name: "phone", Scope: Filter{Accounts: []string{"jar-1"}}})
		expired := issue(KeyRequest{Name: "expired", ExpiresAt: time.Now().Add(24 * time.Hour)})

		add(keyID(named), "https://budget.example.com/mono/hook?a=1&b=2", true, &every)
		pause(add(keyID(named), "https://budget.example.com:8443/paused", true, nil))
		add(keyID(plain), "https://plain.example.com/", true, nil)
		add(keyID(expired), "https://expired.example.com/", true, nil)
		require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", named, "").Code)
		require.Equal(t, http.StatusNoContent, call(t, r.APIHandler(), http.MethodGet, "/relay/v1/events/next", pulls, "").Code)

		// Targets of the account, the admin and adopted.
		healthy := add(ownerAccount, "https://account.example.com/hook", true, nil)
		add(ownerAccount, "https://account.example.com/extra", false, &Filter{Direction: Debit})
		failing := add(ownerAdmin, "https://admin.example.com/hook", true, nil)
		pause(add(ownerAdmin, "https://admin.example.com/paused", false, nil))
		add(ownerAdopted, "https://adopted.example.com/hook", false, nil)
		// One target per field of a filter.
		for i, f := range []Filter{
			{Accounts: []string{"account-1"}}, {Direction: Credit}, {MinAmount: ptr(int64(100))},
			{MaxAmount: ptr(int64(0))}, {CurrencyCodes: []currency.Code{0, 999}},
			{MCC: []MCCRange{{From: 0, To: 9999}}}, {Categories: []mcc.Category{mcc.CategoryUnknown}}, {Hold: ptr(true)},
		} {
			add(ownerAdmin, fmt.Sprintf("https://filter.example.com/%d", i), false, &f)
			time.Sleep(time.Minute) // the validations have a limit a minute
		}
		healthy.mu.Lock()
		healthy.lastSuccess = time.Now()
		healthy.mu.Unlock()
		failing.mu.Lock()
		failing.failingSince = time.Now()
		failing.mu.Unlock()
		// One more change saves the times above.
		_, err = r.UpdateKey(ctx, keyID(plain), KeyUpdate{Name: ptr("")})
		require.NoError(t, err)

		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(os.Getenv(interopOut), "state.json"), data, 0o600))
	})
}

type interopKeys struct{ key *ecdsa.PublicKey }

const interopKeyID = "interop-test-key"

func (k interopKeys) ServerKey(context.Context) (*bank.ServerKey, error) {
	return &bank.ServerKey{ID: interopKeyID, PubKey: k.key}, nil
}

// TestWriteInteropDeliveries writes deliveries.json: what a target got over
// HTTP from two relays, one behind the other, and what a key pulled. The
// signing key is made for the run and kept nowhere.
func TestWriteInteropDeliveries(t *testing.T) {
	if os.Getenv(interopOut) == "" {
		t.Skip(interopOut + " is not set")
	}
	private, err := secp256k1.GeneratePrivateKey()
	require.NoError(t, err)
	keys := interopKeys{&private.ToECDSA().PublicKey}

	got := make(chan interopDelivery, 1)
	target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		got <- interopDelivery{Method: req.Method, Headers: flatHeaders(req.Header), Body: body}
	}))
	defer target.Close()
	// newHandler is a webhook handler that relays to url, and its relay.
	newHandler := func(url string) (http.Handler, *Relay) {
		r, err := New(Options{
			AnyAccount: true, Targets: []Target{{URL: url, AllowInsecure: true}},
			API: &APIOptions{IngressURL: "https://relay.example.com/mono/hook", AdminSecret: NewSecret(adminSecret)},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
		h, err := webhook.NewHandler(t.Context(), webhook.Options{
			Keys: keys, Relay: r,
			OnEvent:    func(context.Context, *webhook.Response) error { return nil },
			OnUnparsed: func(context.Context, *webhook.Unparsed) error { return nil },
		})
		require.NoError(t, err)

		return h, r
	}
	last, lastRelay := newHandler(target.URL)
	middle := httptest.NewServer(last)
	defer middle.Close()
	first, _ := newHandler(middle.URL)

	key, err := lastRelay.IssueKey(t.Context(), KeyRequest{Name: "phone"})
	require.NoError(t, err)
	api := httptest.NewServer(lastRelay.APIHandler())
	defer api.Close()
	pull := func() interopPulled {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, api.URL+"/relay/v1/events/next", http.NoBody)
		require.NoError(t, err)
		req.Header.Set("X-Token", key.Key.Reveal())
		resp, err := api.Client().Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		return interopPulled{Status: resp.StatusCode, Headers: flatHeaders(resp.Header), Body: body}
	}
	require.Equal(t, http.StatusNoContent, pull().Status, "the first request opens the mailbox")

	out := interopDeliveries{
		KeyID:     interopKeyID,
		PublicKey: base64.StdEncoding.EncodeToString(private.PubKey().SerializeUncompressed()),
	}
	// Spaces, an escaped slash and letters outside ASCII: bytes a relay that
	// writes the JSON anew would change.
	const event = `{"type":"StatementItem", "data":{"account":"account-1","statementItem":{"id":%q,"time":%d,` +
		`"description":"Поповнення «Донатики🥰» \/ test","mcc":4829,"originalMcc":4829,"hold":false,"amount":%s,` +
		`"operationAmount":20000,"currencyCode":980,"commissionRate":0,"cashbackAmount":0,"balance":100000}}}`
	for _, tt := range []struct {
		name, amount string
		via          http.Handler
		parses       bool
	}{
		{"one relay", "20000", last, true},
		{"two relays", "20000", first, true},
		{"an event the SDKs cannot parse", "20000.5", last, false},
	} {
		body := fmt.Appendf(nil, event, "interop-"+tt.name, time.Now().Unix(), tt.amount)
		_, err := webhook.Parse(body)
		require.Equal(t, tt.parses, err == nil)
		digest := sha256.Sum256(body)
		r, s, err := ecdsa.Sign(rand.Reader, private.ToECDSA(), digest[:])
		require.NoError(t, err)
		// The bank's form: r and s, 32 bytes each.
		sign := make([]byte, 64)
		r.FillBytes(sign[:32])
		s.FillBytes(sign[32:])
		req := fromBank(t, string(body))
		req.Header.Set("X-Sign", base64.StdEncoding.EncodeToString(sign))
		req.Header.Set("X-Key-Id", interopKeyID)
		rec := httptest.NewRecorder()
		tt.via.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		d := <-got
		d.Name, d.Parses = tt.name, tt.parses
		out.Deliveries = append(out.Deliveries, d)
	}
	out.Pulled = pull()
	require.Equal(t, http.StatusOK, out.Pulled.Status)
	writeInterop(t, "deliveries.json", out)
}
