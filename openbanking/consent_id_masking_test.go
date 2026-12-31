package openbanking_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
)

// The rule is that of monobank-rs: *** and the last four characters of an id
// longer than eight characters, *** for a shorter one.
func TestConsentID_logShowsItsEnd(t *testing.T) {
	for id, want := range map[string]string{
		"":                       "",
		"c":                      "***",
		"12345678":               "***",
		"123456789":              "***6789",
		"f00dcafe-4b1d-4bad3Lqw": "***3Lqw",
		"ЇЇЇЇЇЇЇЇ":               "***", // 16 bytes
		"ЇЇЇЇЇАБВГ":              "***АБВГ",
	} {
		options := openbanking.AccountOptions{ConsentID: id}
		created := openbanking.CreateConsentResponse{ConsentID: id, ConsentStatus: openbanking.ConsentReceived}
		accounts := openbanking.AccountsOptions{AccountOptions: options}
		transactions := openbanking.TransactionsOptions{AccountOptions: options}
		for _, v := range []any{
			options, &options, created, &created, accounts, &accounts, transactions, &transactions,
			[]openbanking.AccountOptions{options}, map[string]openbanking.CreateConsentResponse{"a": created},
		} {
			for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
				out := fmt.Sprintf(verb, v)
				assert.Contains(t, out, "consentId:"+want+" ", "%T %s", v, verb)
				if len(id) > 1 {
					assert.NotContains(t, out, id, "%T %s", v, verb)
				}
			}
		}
		for _, v := range []any{options, &options, created, &created, accounts, &accounts, transactions, &transactions} {
			var text, asJSON bytes.Buffer
			slog.New(slog.NewTextHandler(&text, nil)).Info("x", "v", v)
			slog.New(slog.NewJSONHandler(&asJSON, nil)).Info("x", "v", v)
			assert.Contains(t, asJSON.String(), `"consentId":"`+want+`"`, "%T", v)
			assert.Contains(t, text.String(), "consentId="+quotedIfEmpty(want), "%T", v)
			if len(id) > 1 {
				assert.NotContains(t, text.String()+asJSON.String(), id, "%T", v)
			}
		}
		// Only log output changes.
		b, err := json.Marshal(created)
		require.NoError(t, err)
		assert.Contains(t, string(b), `"consentId":"`+id+`"`)
	}
}

func quotedIfEmpty(s string) string {
	if s == "" {
		return `""`
	}

	return s
}

// No error of a call with a consent has its id: after a refusal, an answer
// that cannot be used, a failure of the network and a context that ended.
func TestConsentID_notInErrors(t *testing.T) {
	const id = "f00dcafe-4b1d-4bad3Lqw"
	options := openbanking.AccountOptions{ConsentID: id, PSUIPAddress: "192.0.2.1"}
	calls := map[string]func(context.Context, *openbanking.Client) error{
		"StartConsentAuthorisation": func(ctx context.Context, c *openbanking.Client) error {
			_, err := c.StartConsentAuthorisation(ctx, id)
			return err
		},
		"Consent": func(ctx context.Context, c *openbanking.Client) error {
			_, err := c.Consent(ctx, id)
			return err
		},
		"ConsentStatus": func(ctx context.Context, c *openbanking.Client) error {
			_, err := c.ConsentStatus(ctx, id)
			return err
		},
		"RevokeConsent": func(ctx context.Context, c *openbanking.Client) error { return c.RevokeConsent(ctx, id) },
		"Accounts": func(ctx context.Context, c *openbanking.Client) error {
			_, err := c.Accounts(ctx, openbanking.AccountsOptions{AccountOptions: options})
			return err
		},
		"Balances": func(ctx context.Context, c *openbanking.Client) error {
			_, err := c.Balances(ctx, "a1", options)
			return err
		},
		"TransactionsAll": func(ctx context.Context, c *openbanking.Client) error {
			for _, err := range c.TransactionsAll(ctx, "a1", openbanking.TransactionsOptions{
				AccountOptions: options, BookingStatus: openbanking.BookingBooked,
			}) {
				if err != nil {
					return err
				}
			}

			return errors.New("no error")
		},
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	for name, call := range calls {
		for _, status := range []int{0, http.StatusOK, http.StatusCreated, http.StatusFound, http.StatusNotFound, http.StatusInternalServerError} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if status == 0 {
					panic(http.ErrAbortHandler)
				}
				w.Header().Set("Location", r.URL.String())
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`<html>`))
			}))
			for _, ctx := range []context.Context{t.Context(), ended} {
				var logged bytes.Buffer
				limiter := monobank.NewKeyedLimiter(1000, 10, 0)
				c := openbanking.New(monobank.WithBaseURL(srv.URL), monobank.WithRetry(1, 0, 0), monobank.WithRateLimiter(limiter),
					monobank.WithLogger(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))))
				err := call(ctx, c)
				require.Error(t, err, name)
				out := fmt.Sprintf("%v %+v %#v %v %+v %#v %v", err, err, err, c, c, c, limiter) + logged.String()
				assert.NotContains(t, out, id, "%s %d", name, status)
			}
			srv.Close()
		}
	}
}
