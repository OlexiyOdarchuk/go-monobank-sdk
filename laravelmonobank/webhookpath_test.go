package laravelmonobank_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// pathOf calls a path helper and fails the test on its error.
func pathOf(t *testing.T, helper func() (laravelmonobank.WebhookPath, error)) laravelmonobank.WebhookPath {
	t.Helper()
	path, err := helper()
	if err != nil {
		t.Fatalf("the path helper failed: %v", err)
	}

	return path
}

// The helper returns the path the route is mounted at: a request to it
// reaches the handler, and the same path with another secret gets 404.
func TestThePersonalWebhookPathIsWhatTheRouteServes(t *testing.T) {
	var r runs
	client := webhookApp(t, &r, monobanktest.NewAcquiringWebhookSigner(t))
	path := pathOf(t, laravelmonobank.From(client.Context()).PersonalWebhookPath)

	if got := path.Reveal(); got != personalPath {
		t.Errorf("Reveal: got %q, want %q", got, personalPath)
	}
	signed := map[string]string{"X-Key-Id": personalKeyID, "X-Sign": personalSign}
	// The bank checks the address with a GET first.
	client.Do(fromTheBank(http.MethodGet, path.Reveal(), "", nil)).AssertStatus(http.StatusOK)
	client.Do(fromTheBank(http.MethodPost, path.Reveal(), personalBody, signed)).AssertStatus(http.StatusOK)
	if got := r.count.Load(); got != 1 {
		t.Errorf("OnEvent ran %d times, want 1", got)
	}

	for _, wrong := range []string{
		path.Reveal() + "x",
		strings.TrimSuffix(path.Reveal(), webhookSecret) + acquiringSecret,
	} {
		client.Do(fromTheBank(http.MethodPost, wrong, personalBody, signed)).AssertStatus(http.StatusNotFound)
	}
	if got := r.count.Load(); got != 1 {
		t.Errorf("OnEvent ran %d times after wrong secrets, want 1", got)
	}
}

func TestTheAcquiringWebhookPathIsWhatTheRouteServes(t *testing.T) {
	var r runs
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	client := webhookApp(t, &r, signer)
	path := pathOf(t, laravelmonobank.From(client.Context()).AcquiringWebhookPath)

	if got := path.Reveal(); got != acquiringPath {
		t.Errorf("Reveal: got %q, want %q", got, acquiringPath)
	}
	signed := map[string]string{"X-Sign": signer.Sign(t, []byte(acquiringBody))}
	client.Do(fromTheBank(http.MethodPost, path.Reveal(), acquiringBody, signed)).AssertStatus(http.StatusOK)
	if got := r.count.Load(); got != 1 {
		t.Errorf("OnEvent ran %d times, want 1", got)
	}

	for _, wrong := range []string{
		path.Reveal() + "x",
		strings.TrimSuffix(path.Reveal(), acquiringSecret) + webhookSecret,
	} {
		client.Do(fromTheBank(http.MethodPost, wrong, acquiringBody, signed)).AssertStatus(http.StatusNotFound)
	}
	if got := r.count.Load(); got != 1 {
		t.Errorf("OnEvent ran %d times after wrong secrets, want 1", got)
	}
}

// The path secret of a Config set in code is the one that is mounted and the
// one the helper returns, not only one read from the environment.
func TestTheWebhookPathFollowsTheSecretSetInCode(t *testing.T) {
	const fromCode = "abcdefghijklmnopqrstuvwxyz012345"
	client := newApp(t, map[string]string{"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET": webhookSecret},
		func(cfg *laravelmonobank.Config) {
			cfg.ClientOptions = append(cfg.ClientOptions, bank(t, monobanktest.NewAcquiringWebhookSigner(t)).Option())
			cfg.PersonalWebhook.OnEvent = onPersonal
			cfg.PersonalWebhookPathSecret = fromCode
		})
	path := pathOf(t, laravelmonobank.From(client.Context()).PersonalWebhookPath)

	if got, want := path.Reveal(), "/webhooks/monobank/personal/"+fromCode; got != want {
		t.Errorf("Reveal: got %q, want %q", got, want)
	}
	client.Do(fromTheBank(http.MethodGet, path.Reveal(), "", nil)).AssertStatus(http.StatusOK)
	client.Do(fromTheBank(http.MethodGet, personalPath, "", nil)).AssertStatus(http.StatusNotFound)
}

// scalarVerbs print the path alone, so the result is the masked path.
var scalarVerbs = []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%10.3v", "%-40s", "%t"}

func TestAWebhookPathMasksItself(t *testing.T) {
	var r runs
	client := webhookApp(t, &r, monobanktest.NewAcquiringWebhookSigner(t))
	m := laravelmonobank.From(client.Context())

	for _, tc := range []struct {
		name   string
		helper func() (laravelmonobank.WebhookPath, error)
		secret string
		want   string
	}{
		{"personal", m.PersonalWebhookPath, webhookSecret, "/webhooks/monobank/personal/***"},
		{"acquiring", m.AcquiringWebhookPath, acquiringSecret, "/webhooks/monobank/acquiring/***"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := pathOf(t, tc.helper)

			if got := path.String(); got != tc.want {
				t.Errorf("String: got %q, want %q", got, tc.want)
			}
			if got := fmt.Sprint(path); got != tc.want {
				t.Errorf("Sprint: got %q, want %q", got, tc.want)
			}
			if got := fmt.Sprint(&path); got != tc.want {
				t.Errorf("Sprint of a pointer: got %q, want %q", got, tc.want)
			}
			for _, verb := range scalarVerbs {
				for name, arg := range map[string]any{"value": path, "pointer": &path} {
					if got := fmt.Sprintf(verb, arg); got != tc.want {
						t.Errorf("Sprintf(%q, %s): got %q, want %q", verb, name, got, tc.want)
					}
				}
			}

			// Inside other values: a field, a slice and a map, and as an
			// error argument.
			holder := struct{ Path laravelmonobank.WebhookPath }{path}
			var logged, loggedJSON strings.Builder
			slog.New(slog.NewTextHandler(&logged, nil)).Info("set", "path", path, "ptr", &path, slog.Any("any", path))
			slog.New(slog.NewJSONHandler(&loggedJSON, nil)).Info("set", "path", path, slog.Group("g", "path", path))
			// No MarshalJSON: unexported fields give an empty object.
			encoded, err := json.Marshal(holder)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(encoded); got != `{"Path":{}}` {
				t.Errorf("json.Marshal of a struct with the path: got %s", got)
			}
			if direct, err := json.Marshal(path); err != nil || string(direct) != "{}" {
				t.Errorf("json.Marshal of the path: got %s, %v, want {}", direct, err)
			}
			for name, shown := range map[string]string{
				"struct field": fmt.Sprintf("%v %+v %#v", holder, holder, holder),
				"slice":        fmt.Sprintf("%v %+v %#v", []laravelmonobank.WebhookPath{path}, []laravelmonobank.WebhookPath{path}, []laravelmonobank.WebhookPath{path}),
				"map":          fmt.Sprintf("%v %+v %#v", map[string]laravelmonobank.WebhookPath{"k": path}, map[string]laravelmonobank.WebhookPath{"k": path}, map[string]laravelmonobank.WebhookPath{"k": path}),
				"error":        fmt.Errorf("could not set %v: %w", path, errors.ErrUnsupported).Error(),
				"slog text":    logged.String(),
				"slog json":    loggedJSON.String(),
				"json":         string(encoded),
			} {
				assertNotContains(t, shown, tc.secret)
				if name != "json" {
					assertContains(t, shown, tc.want)
				}
			}
			if got := strings.Count(logged.String(), tc.want); got != 3 {
				t.Errorf("the text log shows the masked path %d times, want 3: %s", got, logged.String())
			}

			// Reveal is the one way to the secret.
			if got, want := path.Reveal(), strings.TrimSuffix(tc.want, "***")+tc.secret; got != want {
				t.Errorf("Reveal: got %q, want %q", got, want)
			}
		})
	}
}

// A method that returns the path in another way would be a second way out
// for the secret: adding one has to be a decision, so this list fails.
func TestAWebhookPathHasOnlyTheMaskingMethodsAndReveal(t *testing.T) {
	// The pointer's method set holds the value's methods and the pointer's
	// own.
	typ := reflect.TypeFor[*laravelmonobank.WebhookPath]()
	var got []string
	for method := range typ.Methods() {
		got = append(got, method.Name)
	}
	if want := []string{"Format", "LogValue", "Reveal", "String"}; !slices.Equal(got, want) {
		t.Errorf("methods: got %v, want %v", got, want)
	}
	fields := typ.Elem()
	if fields.NumField() != 2 {
		t.Fatalf("fields: got %d, want 2", fields.NumField())
	}
	for field := range fields.Fields() {
		if field.IsExported() {
			t.Errorf("field %s is exported: the secret would be readable without Reveal", field.Name)
		}
		// fmt prints the fields of a value it cannot call methods on. A plain
		// string other than the route's fixed prefix would be printed whole.
		if field.Type.Kind() == reflect.String && field.Name != "prefix" {
			t.Errorf("field %s is a plain string: only prefix, which is no secret, may be", field.Name)
		}
	}
}

// fmt cannot call Format on a value in an unexported field of another
// struct, nor on the operand of a verb it rejects (it prints the fields
// instead), and slog's text handler prints a struct with %+v. The secret is
// behind a pointer, so what is printed there holds no secret.
func TestAWebhookPathKeepsTheSecretOutOfFmtsFieldDump(t *testing.T) {
	var r runs
	client := webhookApp(t, &r, monobanktest.NewAcquiringWebhookSigner(t))
	m := laravelmonobank.From(client.Context())

	// A format that vet would reject, so it is not a constant.
	badVerbs := []string{"%p", "%w", "%z"}
	type holder struct{ path laravelmonobank.WebhookPath }

	for _, tc := range []struct {
		name   string
		helper func() (laravelmonobank.WebhookPath, error)
		secret string
	}{
		{"personal", m.PersonalWebhookPath, webhookSecret},
		{"acquiring", m.AcquiringWebhookPath, acquiringSecret},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := pathOf(t, tc.helper)
			inner := holder{path}
			var logged, loggedPtr strings.Builder
			slog.New(slog.NewTextHandler(&logged, nil)).Info("set", "holder", inner)
			slog.New(slog.NewTextHandler(&loggedPtr, nil)).Info("set", "holder", &inner)
			shown := map[string]string{
				"%v":              fmt.Sprintf("%v", inner),
				"%+v":             fmt.Sprintf("%+v", inner),
				"%#v":             fmt.Sprintf("%#v", inner),
				"%v pointer":      fmt.Sprintf("%v", &inner),
				"%+v pointer":     fmt.Sprintf("%+v", &inner),
				"%#v pointer":     fmt.Sprintf("%#v", &inner),
				"slog text":       logged.String(),
				"slog text, ptr":  loggedPtr.String(),
				"slice of struct": fmt.Sprintf("%+v %#v", []holder{inner}, []holder{inner}),
			}
			for _, verb := range badVerbs {
				shown["bad verb "+verb] = fmt.Sprintf(verb, path)
				shown["Errorf "+verb] = fmt.Errorf("could not set: "+verb, path).Error()
			}
			for name, got := range shown {
				if strings.Contains(got, tc.secret) {
					t.Errorf("%s printed the secret: %s", name, got)
				}
			}
		})
	}
}

// slog's JSON handler marshals a struct with encoding/json, so the path in a
// struct is an empty object there; as an attribute of its own it is the mask.
func TestSlogsJSONHandlerPrintsNoSecretForAPathInAStruct(t *testing.T) {
	var r runs
	client := webhookApp(t, &r, monobanktest.NewAcquiringWebhookSigner(t))
	path := pathOf(t, laravelmonobank.From(client.Context()).PersonalWebhookPath)
	holder := struct{ Path laravelmonobank.WebhookPath }{path}

	var logged strings.Builder
	slog.New(slog.NewJSONHandler(&logged, nil)).Info("set", "holder", holder, "path", path)

	assertNotContains(t, logged.String(), webhookSecret)
	assertContains(t, logged.String(), `"holder":{"Path":{}}`)
	assertContains(t, logged.String(), `"path":"/webhooks/monobank/personal/***"`)
}

// With a fallback route of the application, a GET to an unknown path gets the
// fallback's answer, while a GET with a wrong secret gets the route's 404:
// the documentation says that the 404 shows the prefix exists.
func TestAFallbackRouteAnswersUnknownGetsButNotAWrongSecret(t *testing.T) {
	var r runs
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	srv := bank(t, signer)
	client := newAppWith(t, laravel.Options{Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
		route.Fallback(func(*web.Request) *web.Response { return web.Text("fallback") })
	}}}, map[string]string{
		"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET": webhookSecret,
	}, func(cfg *laravelmonobank.Config) {
		cfg.ClientOptions = append(cfg.ClientOptions, srv.Option())
		cfg.PersonalWebhook.OnEvent = func(context.Context, *webhook.Response) error { return r.run() }
	})
	path := pathOf(t, laravelmonobank.From(client.Context()).PersonalWebhookPath)

	client.Do(fromTheBank(http.MethodGet, "/no/such/path", "", nil)).AssertStatus(http.StatusOK).AssertSee("fallback")
	client.Do(fromTheBank(http.MethodGet, path.Reveal()+"x", "", nil)).AssertStatus(http.StatusNotFound)
	client.Do(fromTheBank(http.MethodGet, path.Reveal(), "", nil)).AssertStatus(http.StatusOK)
}

// The zero value holds no path: it prints the mask, as every value does,
// Reveal is empty, and nothing panics. Nor does a nil pointer in fmt or slog.
func TestTheZeroWebhookPathPrintsTheMask(t *testing.T) {
	var path laravelmonobank.WebhookPath

	if got := path.Reveal(); got != "" {
		t.Errorf("Reveal: got %q, want empty", got)
	}
	for _, verb := range scalarVerbs {
		if got := fmt.Sprintf(verb, path); got != "***" {
			t.Errorf("Sprintf(%q): got %q, want ***", verb, got)
		}
	}
	if got := path.String(); got != "***" {
		t.Errorf("String: got %q, want ***", got)
	}
	var logged strings.Builder
	slog.New(slog.NewTextHandler(&logged, nil)).Info("set", "path", path)
	assertContains(t, logged.String(), "path=***")

	// A nil *WebhookPath cannot call its value methods: fmt prints <nil>,
	// slog recovers, and neither shows a path.
	var nilPath *laravelmonobank.WebhookPath
	assertContains(t, fmt.Sprintf("%v|%+v|%#v|%s", nilPath, nilPath, nilPath, nilPath), "<nil>")
	logged.Reset()
	slog.New(slog.NewTextHandler(&logged, nil)).Info("set", "path", nilPath)
	assertNotContains(t, logged.String(), "/webhooks")
}

// A route that is not mounted has no path: the error names the variable and
// the field, wraps ErrNotConfigured, and holds the value of no secret.
func TestAnUnmountedRouteHasNoWebhookPath(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	srv := bank(t, signer)
	onlyAcquiring := newApp(t, map[string]string{
		"MONOBANK_ACQUIRING_TOKEN":               "merchant-token",
		"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET": acquiringSecret,
	}, func(cfg *laravelmonobank.Config) {
		cfg.ClientOptions = append(cfg.ClientOptions, srv.Option())
		cfg.AcquiringWebhook.OnEvent = onAcquiring
	})
	onlyPersonal := newApp(t, map[string]string{
		"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET": webhookSecret,
	}, func(cfg *laravelmonobank.Config) {
		cfg.ClientOptions = append(cfg.ClientOptions, srv.Option())
		cfg.PersonalWebhook.OnEvent = onPersonal
	})
	nothing := newApp(t, nil)

	for _, tc := range []struct {
		name     string
		m        *laravelmonobank.Monobank
		helper   func(*laravelmonobank.Monobank) (laravelmonobank.WebhookPath, error)
		variable string
		field    string
		secrets  []string
	}{
		{"personal, only acquiring is mounted", laravelmonobank.From(onlyAcquiring.Context()),
			(*laravelmonobank.Monobank).PersonalWebhookPath,
			"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET", "PersonalWebhook.OnEvent", []string{acquiringSecret}},
		{"acquiring, only personal is mounted", laravelmonobank.From(onlyPersonal.Context()),
			(*laravelmonobank.Monobank).AcquiringWebhookPath,
			"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET", "AcquiringWebhook.OnEvent", []string{webhookSecret}},
		{"personal, nothing is mounted", laravelmonobank.From(nothing.Context()),
			(*laravelmonobank.Monobank).PersonalWebhookPath,
			"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET", "PersonalWebhook.OnEvent", nil},
		{"acquiring, nothing is mounted", laravelmonobank.From(nothing.Context()),
			(*laravelmonobank.Monobank).AcquiringWebhookPath,
			"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET", "AcquiringWebhook.OnEvent", nil},
		{"personal, before Register", laravelmonobank.New(),
			(*laravelmonobank.Monobank).PersonalWebhookPath,
			"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET", "PersonalWebhook.OnEvent", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, err := tc.helper(tc.m)

			if err == nil {
				t.Fatalf("got the path %v, want an error", path)
			}
			if !errors.Is(err, laravelmonobank.ErrNotConfigured) {
				t.Errorf("the error does not wrap ErrNotConfigured: %v", err)
			}
			assertContains(t, err.Error(), tc.variable)
			assertContains(t, err.Error(), tc.field)
			for _, secret := range tc.secrets {
				assertNotContains(t, err.Error(), secret)
			}
			if got := path.Reveal(); got != "" {
				t.Errorf("Reveal of the path next to an error: got %q, want empty", got)
			}
		})
	}
}
