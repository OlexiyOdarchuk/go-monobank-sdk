package laravelmonobank_test

import (
	"maps"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
)

// variables are every variable the package reads. Each test starts with
// all of them unset, so a developer's own environment does not change the
// results.
var variables = []string{
	"MONOBANK_PERSONAL_TOKEN",
	"MONOBANK_ACQUIRING_TOKEN",
	"MONOBANK_ACQUIRING_TEST_TOKEN",
	"MONOBANK_BUSINESS_TOKEN",
	"MONOBANK_INSTALLMENT_STORE_ID",
	"MONOBANK_INSTALLMENT_SECRET",
	"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET",
	"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET",
}

// webhookSecret is a valid path secret.
const webhookSecret = "0123456789abcdef0123456789abcdef"

// env returns every variable unset, then vars.
func env(vars map[string]string) map[string]string {
	all := make(map[string]string, len(variables)+len(vars))
	for _, name := range variables {
		all[name] = ""
	}
	maps.Copy(all, vars)

	return all
}

// newApp builds a test application with the package, the variables in
// vars, and the package's configure functions.
func newApp(t testing.TB, vars map[string]string, configure ...func(cfg *laravelmonobank.Config)) *laraveltest.Client {
	t.Helper()

	return newAppWith(t, laravel.Options{}, vars, configure...)
}

// newAppWith is newApp on top of options, for a test that adds routes or
// error handling of the application's own.
func newAppWith(t testing.TB, options laravel.Options, vars map[string]string, configure ...func(cfg *laravelmonobank.Config)) *laraveltest.Client {
	t.Helper()
	options.Packages = append(options.Packages, laravelmonobank.New(configure...))

	return laraveltest.New(t, options, laraveltest.Env(env(vars)))
}

// startError returns the error that stops an application with the package
// from starting. It fails the test when the application starts.
func startError(t *testing.T, vars map[string]string, configure ...func(cfg *laravelmonobank.Config)) string {
	t.Helper()
	app, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(env(vars)),
		Packages: []laravel.Package{laravelmonobank.New(configure...)},
	})
	if err == nil {
		_ = app.Close()
		t.Fatal("the application started, want an error")
	}

	return err.Error()
}

// starts fails the test when an application with the package does not
// start.
func starts(t *testing.T, vars map[string]string, configure ...func(cfg *laravelmonobank.Config)) {
	t.Helper()
	app, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(env(vars)),
		Packages: []laravel.Package{laravelmonobank.New(configure...)},
	})
	if err != nil {
		t.Fatalf("the application did not start: %v", err)
	}
	_ = app.Close()
}

func assertContains(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("got %q, want it to contain %q", got, want)
	}
}

func assertNotContains(t *testing.T, got, unwanted string) {
	t.Helper()
	if strings.Contains(got, unwanted) {
		t.Errorf("got %q, want it without %q", got, unwanted)
	}
}
