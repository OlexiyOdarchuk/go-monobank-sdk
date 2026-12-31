package undoc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// An optional field that a call reads as absent, because it came as another
// JSON type, is reported as in monobank-rs: an unknown value, with its type and
// never its text. A row that is refused is a body that does not decode.
func TestClientCalls_FieldsLeftOut(t *testing.T) {
	quietDefault(t)
	calls := map[string]func(t *testing.T) error{
		"personal": func(t *testing.T) error { _, err := personal.New("t").ClientInfo(t.Context()); return err },
		"rates":    func(t *testing.T) error { _, err := bank.New().Rates(t.Context()); return err },
		"statement": func(t *testing.T) error {
			from := time.Unix(1_700_000_000, 0)
			_, err := personal.New("t").Transactions(t.Context(), "0", from, from.Add(time.Hour))

			return err
		},
		"access": func(t *testing.T) error {
			c, err := corporate.New(corpAuth{})
			require.NoError(t, err)

			return c.CheckAuth(t.Context(), "r")
		},
		"rename": func(t *testing.T) error {
			c, err := corporate.New(corpAuth{})
			require.NoError(t, err)
			_, err = c.Rename(t.Context(), "New")

			return err
		},
		"cancel": func(t *testing.T) error {
			c, err := corporate.New(corpAuth{})
			require.NoError(t, err)
			_, err = c.RenameCancel(t.Context())

			return err
		},
		"settings": func(t *testing.T) error {
			c, err := corporate.New(corpAuth{})
			require.NoError(t, err)
			_, err = c.GetSettings(t.Context())

			return err
		},
	}
	const dropped = "unknown-value decoded-as-unknown "
	for name, tc := range map[string]struct {
		call, body string
		refused    bool
		want       []string
	}{
		"client info": {"personal", `{"clientId":"c","name":5,"jars":[{"id":"j","goal":"SECRET"},{"id":"k","goal":"SECRET2"}],"accounts":[{"id":"a","maskedPan":[{}]}]}`, false, []string{
			dropped + "name integer", dropped + "jars[].goal string", dropped + "accounts[].maskedPan[] object",
		}},
		"an unknown value too": {"personal", `{"clientId":"c","name":5,"accounts":[{"id":"a","type":"newCard"}]}`, false, []string{
			dropped + "accounts[].type string", dropped + "name integer",
		}},
		"rates":                  {"rates", `[{"currencyCodeA":840,"currencyCodeB":980,"rateBuy":"SECRET"}]`, false, []string{dropped + "[].rateBuy string"}},
		"settings":               {"settings", `{"id":"k","canRename":"SECRET"}`, false, []string{dropped + "canRename string"}},
		"statement field":        {"statement", `[{"id":"a","time":1,"amount":1,"hold":"SECRET"}]`, false, []string{dropped + "[].hold string"}},
		"statement row":          {"statement", `[{"id":"a","time":1,"amount":1},{"id":"b","time":1,"amount":"SECRET"}]`, true, []string{"unparsed returned-decode-error [].amount string"}},
		"a field the call needs": {"rename", `{"renameRequest":"SECRET"}`, true, []string{"unparsed returned-decode-error renameRequest string"}},
		"access":                 {"access", `{"validUntil":"SECRET"}`, true, []string{"unparsed returned-decode-error validUntil string"}},
		"no code in an account":  {"personal", `{"clientId":"c","accounts":[{"id":"a","currencyCode":1000}]}`, false, []string{dropped + "accounts[].currencyCode integer"}},
		"no code in a row":       {"statement", `[{"id":"a","time":1,"amount":1,"currencyCode":-1}]`, true, []string{"unparsed returned-decode-error [].currencyCode integer"}},
		"no code in the rates":   {"rates", `[{"currencyCodeA":1000,"currencyCodeB":980}]`, true, []string{"unparsed returned-decode-error [].currencyCodeA integer"}},
		// A report has no form for a field that came twice.
		"repeated": {"rename", `{"renameRequest":{"id":"a"},"renameRequest":{"id":"b"}}`, true, nil},
		// The call does not take the answer, so its new field is not looked at.
		"another name":       {"rename", `{"renameRequest":{"name":"SECRET","status":"review"},"fresh":1}`, true, nil},
		"a refused rename":   {"rename", `{"renameRequest":{"name":"New","status":"declined"},"fresh":1}`, true, nil},
		"not canceled":       {"cancel", `{"renameRequest":{"status":"review"},"fresh":1}`, true, nil},
		"text of a currency": {"statement", `[{"id":"a","time":1,"amount":1,"currencyCode":"UAH"}]`, false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			answerAll(t, tc.body)
			synctest.Test(t, func(t *testing.T) {
				reports := capture(t)
				assert.Equal(t, tc.refused, calls[tc.call](t) != nil)
				synctest.Wait()
				var got []string
				for _, r := range *reports {
					var parts struct {
						Kind, Action string
						Expected     struct{ Path string }
						Got          struct{ Type string }
					}
					require.NoError(t, json.Unmarshal(r.JSON(), &parts))
					got = append(got, fmt.Sprintf("%s %s %s %s", parts.Kind, parts.Action, parts.Expected.Path, parts.Got.Type))
					for _, text := range []string{string(r.JSON()), r.Warn(), r.IssueURL()} {
						assert.NotContains(t, text, "SECRET")
					}
				}
				assert.ElementsMatch(t, tc.want, got)
			})
		})
	}
}

// The spec: cause is "Коментар оператора (declined/approved) або машинний код
// причини" (the operator's comment, or the code of a failure), so any text is
// documented.
func TestClientCalls_CauseOfARename(t *testing.T) {
	was := slog.Default()
	t.Cleanup(func() { slog.SetDefault(was) })
	var logged bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelWarn})))
	for name, call := range map[string]func(ctx context.Context, c *corporate.Client) error{
		"Rename":      func(ctx context.Context, c *corporate.Client) error { _, err := c.Rename(ctx, "New"); return err },
		"GetSettings": func(ctx context.Context, c *corporate.Client) error { _, err := c.GetSettings(ctx); return err },
	} {
		for _, status := range []string{"approved", "declined", "failed"} {
			t.Run(name+" "+status, func(t *testing.T) {
				logged.Reset()
				id := ""
				if name == "GetSettings" {
					id = `"id":"k",`
				}
				answerAll(t, `{`+id+`"renameRequest":{"name":"New","status":"`+status+`","cause":"comment"}}`)
				synctest.Test(t, func(t *testing.T) {
					reports := capture(t)
					c, err := corporate.New(corpAuth{})
					require.NoError(t, err)
					err = call(t.Context(), c)
					assert.Equal(t, name == "Rename" && status != "approved", err != nil)
					synctest.Wait()
					assert.Empty(t, *reports)
					assert.Empty(t, logged.String())
				})
			})
		}
	}
}
