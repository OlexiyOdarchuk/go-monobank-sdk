package laravelmonobank_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"go.laravel.com/laraveltest"
	"go.laravel.com/urls"
)

// The spec's callback example, signed with the sandbox secret: the vector
// of the installment package's tests.
const (
	installmentPath      = "/webhooks/monobank/installment"
	installmentSecret    = "secret_98765432--123-123"
	installmentBody      = `{"order_id":"fa4a8249-336e-4e6d-9b85-79bc8be62377","state":"IN_PROCESS","order_sub_state":"WAITING_FOR_STORE_CONFIRM"}`
	installmentSignature = "CE1ALTdJn2dCaK6XWvxgcsOwVx8l5eB9n9gwnpwV4Bs="
)

// installmentApp is an application with the installment client and the
// installment route, whose OnEvent counts in r; configure, when given,
// changes the rest of the route's options.
func installmentApp(t *testing.T, r *runs, configure ...func(cfg *laravelmonobank.Config)) *laraveltest.Client {
	t.Helper()

	return newApp(t, map[string]string{
		"MONOBANK_INSTALLMENT_STORE_ID": "test_store_with_confirm",
		"MONOBANK_INSTALLMENT_SECRET":   installmentSecret,
	}, func(cfg *laravelmonobank.Config) {
		for _, c := range configure {
			c(cfg)
		}
		cfg.InstallmentCallback.OnEvent = func(ctx context.Context, info *installment.OrderStateInfo) error {
			// The ctx carries the application.
			if _, err := laravelmonobank.From(ctx).Installment(); err != nil {
				t.Errorf("Installment: %v", err)
			}
			if info.OrderSubState != installment.SubWaitingForStoreConfirm {
				t.Errorf("order_sub_state: got %q", info.OrderSubState)
			}

			return r.run()
		}
	})
}

func postInstallment(client *laraveltest.Client, signature, body string) int {
	header := map[string]string{}
	if signature != "" {
		header[installment.HeaderSignature] = signature
	}

	return client.Do(fromTheBank(http.MethodPost, installmentPath, body, header)).Status
}

func TestASignedInstallmentCallbackRunsOnEventOnce(t *testing.T) {
	var r runs
	client := installmentApp(t, &r)

	if got := postInstallment(client, installmentSignature, installmentBody); got != http.StatusOK {
		t.Errorf("status %d, want 200", got)
	}
	// The same callback again: the in-memory deduper answers it.
	if got := postInstallment(client, installmentSignature, installmentBody); got != http.StatusOK {
		t.Errorf("repeat: status %d, want 200", got)
	}
	if got := r.count.Load(); got != 1 {
		t.Errorf("OnEvent ran %d times, want 1", got)
	}
}

func TestAnUnsignedOrForgedInstallmentCallbackIs401(t *testing.T) {
	var r runs
	client := installmentApp(t, &r)

	if got := postInstallment(client, "", installmentBody); got != http.StatusUnauthorized {
		t.Errorf("unsigned: status %d, want 401", got)
	}
	changed := strings.Replace(installmentBody, "IN_PROCESS", "FAIL", 1)
	if got := postInstallment(client, installmentSignature, changed); got != http.StatusUnauthorized {
		t.Errorf("changed body: status %d, want 401", got)
	}
	if got := r.count.Load(); got != 0 {
		t.Errorf("OnEvent ran %d times, want 0", got)
	}
}

func TestAFailedInstallmentOnEventAnswers500AndTheRepeatRunsItAgain(t *testing.T) {
	r := runs{failFirst: 1}
	client := installmentApp(t, &r)

	if got := postInstallment(client, installmentSignature, installmentBody); got != http.StatusInternalServerError {
		t.Errorf("status %d, want 500", got)
	}
	// The failure left the key unrecorded: the same callback runs OnEvent
	// again, and once that succeeded, a third one does not.
	for range 2 {
		if got := postInstallment(client, installmentSignature, installmentBody); got != http.StatusOK {
			t.Errorf("status %d, want 200", got)
		}
	}
	if got := r.count.Load(); got != 2 {
		t.Errorf("OnEvent ran %d times, want 2", got)
	}
}

func TestTheInstallmentRouteKeepsTheApplicationsDeduper(t *testing.T) {
	var r runs
	own := installment.NewMemoryDeduper(8)
	client := installmentApp(t, &r, func(cfg *laravelmonobank.Config) {
		cfg.InstallmentCallback.Dedup = own
	})

	if got := postInstallment(client, installmentSignature, installmentBody); got != http.StatusOK {
		t.Errorf("status %d, want 200", got)
	}
	if got := own.Len(); got != 1 {
		t.Errorf("the application's deduper has %d keys, want 1", got)
	}
}

func TestNoDedupTurnsDeduplicationOffOnTheInstallmentRoute(t *testing.T) {
	var r runs
	client := installmentApp(t, &r, func(cfg *laravelmonobank.Config) {
		cfg.InstallmentCallback.NoDedup = true
	})

	for range 2 {
		if got := postInstallment(client, installmentSignature, installmentBody); got != http.StatusOK {
			t.Errorf("status %d, want 200", got)
		}
	}
	if got := r.count.Load(); got != 2 {
		t.Errorf("OnEvent ran %d times, want 2", got)
	}
}

func TestTheInstallmentRouteHasNoGet(t *testing.T) {
	var r runs
	client := installmentApp(t, &r)

	client.Do(fromTheBank(http.MethodGet, installmentPath, "", nil)).AssertStatus(http.StatusMethodNotAllowed)
}

func TestTheInstallmentRouteNameBuildsItsAddress(t *testing.T) {
	var r runs
	client := installmentApp(t, &r)

	got, err := urls.Route(client.Context(), laravelmonobank.InstallmentCallbackRoute)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, installmentPath) {
		t.Errorf("address %q, want one ending with %s", got, installmentPath)
	}
}

// The installment client alone mounts no route: OnEvent does.
func TestTheInstallmentClientAloneMountsNoRoute(t *testing.T) {
	client := newApp(t, map[string]string{
		"MONOBANK_INSTALLMENT_STORE_ID": "test_store_with_confirm",
		"MONOBANK_INSTALLMENT_SECRET":   installmentSecret,
	})

	client.Do(fromTheBank(http.MethodPost, installmentPath, installmentBody,
		map[string]string{installment.HeaderSignature: installmentSignature})).AssertStatus(http.StatusNotFound)
}

func TestTheInstallmentRouteWithoutTheInstallmentClientStopsTheStart(t *testing.T) {
	got := startError(t, nil, func(cfg *laravelmonobank.Config) {
		cfg.InstallmentCallback.OnEvent = func(context.Context, *installment.OrderStateInfo) error { return nil }
	})
	assertContains(t, got, "MONOBANK_INSTALLMENT_STORE_ID and MONOBANK_INSTALLMENT_SECRET are not")
}

// An application's own client checks the callbacks, also without the
// installment variables.
func TestTheApplicationsOwnInstallmentClientChecksCallbacks(t *testing.T) {
	own, err := installment.New("test_store_with_confirm", installmentSecret)
	if err != nil {
		t.Fatal(err)
	}
	var r runs
	client := newApp(t, nil, func(cfg *laravelmonobank.Config) {
		cfg.InstallmentCallback.Client = own
		cfg.InstallmentCallback.OnEvent = func(context.Context, *installment.OrderStateInfo) error { return r.run() }
	})

	if got := postInstallment(client, installmentSignature, installmentBody); got != http.StatusOK {
		t.Errorf("status %d, want 200", got)
	}
	if got := r.count.Load(); got != 1 {
		t.Errorf("OnEvent ran %d times, want 1", got)
	}
}
