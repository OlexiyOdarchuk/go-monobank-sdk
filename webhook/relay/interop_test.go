package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

func interopFile(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "interop", name))
	require.NoError(t, err)

	return data
}

// stateRows are the keys or targets of a state file by their id.
func stateRows(t *testing.T, data []byte, list string) map[string]any {
	t.Helper()
	var file map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	require.NoError(t, dec.Decode(&file))
	out := make(map[string]any)
	rows, _ := file[list].([]any)
	for _, row := range rows {
		m, ok := row.(map[string]any)
		require.True(t, ok)
		id, ok := m["id"].(string)
		require.True(t, ok)
		out[id] = m
	}

	return out
}

// The directories of testdata/interop, by the SDK whose relay wrote the files.
var interopSDKs = []string{"go", "rust"}

// A state file that a relay of either SDK wrote loads whole, and is written
// again with the same content. The one of this SDK is from before the reader
// became strict.
func TestStateFileOfEitherSDKLoads(t *testing.T) {
	for _, sdk := range interopSDKs {
		t.Run(sdk, func(t *testing.T) { stateFileLoads(t, sdk+"/state.json") })
	}
}

func stateFileLoads(t *testing.T, name string) {
	t.Helper()
	data := interopFile(t, name)
	path := filepath.Join(t.TempDir(), "state.json")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	r, err := New(Options{
		AnyAccount: true,
		OnError:    func(err error) { t.Errorf("reported: %v", err) },
		API: &APIOptions{
			IngressURL: "https://relay.example.com/mono/hook", AdminSecret: NewSecret(adminSecret),
			AccountCheck: &AccountCheck{ClientID: ownerID}, StateFile: path,
		},
	})
	require.NoError(t, err)

	keys, err := r.Keys()
	require.NoError(t, err)
	byName := make(map[string]KeyInfo)
	for _, k := range keys {
		byName[k.Name] = k
	}
	require.Len(t, byName, 3, "every key but the expired one")
	named := byName[`Бот "Донатики" 🥰`]
	assert.Equal(t, 3, named.MaxTargets)
	// The file of Go has the last second of the year 9999, later than the maximum.
	assert.Equal(t, int64(253402207200), named.ExpiresAt.Unix())
	assert.EqualValues(t, 946684800, named.CreatedAt.Unix())
	assert.EqualValues(t, 946684800, named.LastUsedAt.Unix())
	assert.Equal(t, Filter{
		Accounts: []string{"account-1", "jar-1"}, Direction: Credit, MinAmount: ptr(int64(0)),
		MaxAmount: ptr(int64(9223372036854775807)), CurrencyCodes: []currency.Code{980, 840},
		MCC:        []MCCRange{{From: 5411, To: 5411}, {From: 5811, To: 5814}},
		Categories: []mcc.Category{mcc.CategoryGroceries, mcc.CategoryRestaurants},
		Hold:       ptr(false),
	}, named.Scope)
	assert.Equal(t, []string{"jar-1"}, byName["phone"].Scope.Accounts)
	unset, ok := byName[""]
	require.True(t, ok)
	assert.Equal(t, Filter{}, unset.Scope)
	assert.True(t, unset.ExpiresAt.IsZero())
	assert.True(t, unset.LastUsedAt.IsZero())

	paused := 0
	for _, g := range r.registrations(true) {
		assert.False(t, g.heldBack, g.target.url)
		if g.paused {
			paused++
		}
	}
	assert.Equal(t, 2, paused)

	// A change writes the file: only the expired key and its target go.
	_, err = r.UpdateKey(t.Context(), unset.ID, KeyUpdate{Name: ptr("")})
	require.NoError(t, err)
	written, err := os.ReadFile(path)
	require.NoError(t, err)
	wantKeys, wantTargets := stateRows(t, data, "keys"), stateRows(t, data, "targets")
	require.Len(t, wantKeys, 4)
	require.Len(t, wantTargets, 17)
	for id, row := range wantKeys {
		if m, ok := row.(map[string]any); ok && m["expiresAt"] == json.Number("253402300799") {
			m["expiresAt"] = json.Number("253402207200")
		}
		if m, ok := row.(map[string]any); ok && m["name"] == "expired" {
			delete(wantKeys, id)
			for target, row := range wantTargets {
				if m, ok := row.(map[string]any); ok && m["owner"] == id {
					delete(wantTargets, target)
				}
			}
		}
	}
	require.Len(t, wantTargets, 16)
	assert.Equal(t, wantKeys, stateRows(t, written, "keys"))
	assert.Equal(t, wantTargets, stateRows(t, written, "targets"))

	_, _, err = loadState(path)
	require.NoError(t, err)
}

// Deliveries as a relay of either SDK sent them, and a pulled event, pass a
// receiver of this one: the signature is checked over the exact bytes.
func TestRecordedDeliveriesAreAccepted(t *testing.T) {
	for _, sdk := range interopSDKs {
		t.Run(sdk, func(t *testing.T) { deliveriesAreAccepted(t, sdk+"/deliveries.json") })
	}
}

func deliveriesAreAccepted(t *testing.T, name string) {
	t.Helper()
	var file interopDeliveries
	require.NoError(t, json.Unmarshal(interopFile(t, name), &file))
	point, err := base64.StdEncoding.DecodeString(file.PublicKey)
	require.NoError(t, err)
	public, err := secp256k1.ParsePubKey(point)
	require.NoError(t, err)

	receive := func(t *testing.T, headers map[string]string, body []byte) (parsed, unparsed int) {
		t.Helper()
		h, err := webhook.NewHandler(t.Context(), webhook.Options{
			Keys: interopKeys{public.ToECDSA()},
			OnEvent: func(context.Context, *webhook.Response) error {
				parsed++

				return nil
			},
			OnUnparsed: func(context.Context, *webhook.Unparsed) error {
				unparsed++

				return nil
			},
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader(body))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		return parsed, unparsed
	}

	hops := []string{"1", "2", "1"}
	require.Len(t, file.Deliveries, len(hops))
	for i, d := range file.Deliveries {
		t.Run(d.Name, func(t *testing.T) {
			assert.Equal(t, http.MethodPost, d.Method)
			assert.Equal(t, hops[i], d.Headers[HopsHeader])
			assert.Equal(t, file.KeyID, d.Headers["X-Key-Id"])
			parsed, unparsed := receive(t, d.Headers, d.Body)
			if d.Parses {
				assert.Equal(t, []int{1, 0}, []int{parsed, unparsed})
			} else {
				assert.Equal(t, []int{0, 1}, []int{parsed, unparsed})
			}
		})
	}
	t.Run("pulled", func(t *testing.T) {
		assert.Equal(t, http.StatusOK, file.Pulled.Status)
		assert.Equal(t, file.Deliveries[0].Body, file.Pulled.Body)
		assert.Regexp(t, `^[a-z2-7]{16}\.1$`, file.Pulled.Headers["X-Mono-Relay-Cursor"])
		parsed, _ := receive(t, file.Pulled.Headers, file.Pulled.Body)
		assert.Equal(t, 1, parsed)
	})
}
