package laravelmonobank_test

import (
	"context"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
)

// stopWithin bounds what a test waits for; nothing in them takes that long.
const stopWithin = 20 * time.Second

func ended() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	return ctx
}

// Over HTTP/2 the server's Shutdown does not wait for a delivery whose
// sender has hung up. WaitForHandlers does, for each route, and its error
// names the receivers that are still busy.
func TestWaitForHandlersOverHTTP2(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	deliveries := map[string]func(t *testing.T) *http.Request{
		"webhook": func(*testing.T) *http.Request {
			return fromTheBank(http.MethodPost, personalPath, personalBody,
				map[string]string{"X-Sign": personalSign, "X-Key-Id": personalKeyID})
		},
		"acquiring": func(t *testing.T) *http.Request {
			return fromTheBank(http.MethodPost, acquiringPath, acquiringBody,
				map[string]string{"X-Sign": signer.Sign(t, []byte(acquiringBody))})
		},
		"business": func(t *testing.T) *http.Request {
			return businessDelivery(t, businessPath, businessSigningSecret, businessAccessToken)
		},
		"installment": func(*testing.T) *http.Request {
			return fromTheBank(http.MethodPost, installmentPath, installmentBody,
				map[string]string{installment.HeaderSignature: installmentSignature})
		},
	}
	for name, busy := range map[string][]string{
		"personal":    {"webhook"},
		"acquiring":   {"acquiring"},
		"business":    {"business"},
		"installment": {"installment"},
		"all":         {"webhook", "acquiring", "business", "installment"},
	} {
		t.Run(name, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var finished atomic.Int32
			block := func() error {
				entered <- struct{}{}
				<-release
				finished.Add(1)

				return nil
			}
			bankServer := bank(t, signer)
			mono := laravelmonobank.New(func(cfg *laravelmonobank.Config) {
				cfg.ClientOptions = append(cfg.ClientOptions, bankServer.Option())
				cfg.PersonalWebhook.OnEvent = func(context.Context, *webhook.Response) error { return block() }
				cfg.AcquiringWebhook.OnEvent = func(context.Context, *acquiring.InvoiceStatusResponse) error { return block() }
				cfg.InstallmentCallback.OnEvent = func(context.Context, *installment.OrderStateInfo) error { return block() }
				cfg.BusinessWebhook = businessOptions(t, &runs{})
				cfg.BusinessWebhook.OnEvent = func(context.Context, *business.WebhookEvent) error { return block() }
			})
			app, err := laravel.New(laravel.Options{
				Config: laraveltest.Config(),
				Logger: slog.New(slog.DiscardHandler),
				Env: config.NewEnv(env(map[string]string{
					"MONOBANK_ACQUIRING_TOKEN":               "merchant-token",
					"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET":  webhookSecret,
					"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET": acquiringSecret,
					"MONOBANK_INSTALLMENT_STORE_ID":          "test_store_with_confirm",
					"MONOBANK_INSTALLMENT_SECRET":            installmentSecret,
				})),
				Packages: []laravel.Package{mono},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = app.Close() }()
			srv := httptest.NewUnstartedServer(app)
			srv.EnableHTTP2 = true
			srv.StartTLS()
			defer srv.Close()

			sending, hangUp := context.WithCancel(t.Context())
			defer hangUp()
			answers := make(chan error, len(busy))
			for _, receiver := range busy {
				from := deliveries[receiver](t)
				req, err := http.NewRequestWithContext(sending, http.MethodPost, srv.URL+from.URL.Path, from.Body)
				if err != nil {
					t.Fatal(err)
				}
				req.Header = from.Header
				go func() {
					res, err := srv.Client().Do(req)
					if err == nil {
						_ = res.Body.Close()
					}
					answers <- err
				}()
				// Before the next one, so that all of them share one connection.
				select {
				case <-entered:
				case <-time.After(stopWithin):
					t.Fatal("a delivery did not reach OnEvent")
				}
			}
			hangUp()
			for range busy {
				if err := <-answers; err == nil {
					t.Error("a delivery was answered before OnEvent returned")
				}
			}

			stopping, cancel := context.WithTimeout(t.Context(), stopWithin)
			defer cancel()
			if err := srv.Config.Shutdown(stopping); err != nil {
				t.Fatalf("Shutdown: %v", err)
			}
			if got := finished.Load(); got != 0 {
				t.Fatalf("%d events finished before Shutdown returned: it waited for them", got)
			}
			err = mono.WaitForHandlers(ended())
			if err == nil {
				t.Fatal("WaitForHandlers: no error while OnEvent runs")
			}
			for receiver := range deliveries {
				line := receiver + ": deliveries still being processed: 1"
				if want := len(busy) == 4 || busy[0] == receiver; strings.Contains(err.Error(), line) != want {
					t.Errorf("error %q: names %s: want %v", err, receiver, want)
				}
			}

			waited := make(chan error, 1)
			go func() { waited <- mono.WaitForHandlers(stopping) }()
			// One after another, so the wait has to outlast every one.
			for range busy {
				select {
				case err := <-waited:
					t.Fatalf("WaitForHandlers returned while OnEvent runs: %v", err)
				case release <- struct{}{}:
				}
			}
			if err := <-waited; err != nil {
				t.Errorf("WaitForHandlers: %v", err)
			}
			if got := finished.Load(); got != int32(len(busy)) {
				t.Errorf("%d events finished, want %d", got, len(busy))
			}
		})
	}
}

func TestWaitForHandlersWithoutRoutesReturnsAtOnce(t *testing.T) {
	if err := laravelmonobank.New().WaitForHandlers(ended()); err != nil {
		t.Errorf("before Register: %v", err)
	}
	if err := laravelmonobank.From(newApp(t, nil).Context()).WaitForHandlers(ended()); err != nil {
		t.Errorf("no route: %v", err)
	}
}

// serveApp runs app with Laravel's own server and returns its address and
// a function that stops it and waits until Serve has returned.
func serveApp(t *testing.T, app *laravel.App) (address string, stop func()) {
	t.Helper()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address = free.Addr().String()
	_ = free.Close()
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- app.Serve(ctx, address) }()
	for deadline := time.Now().Add(stopWithin); ; time.Sleep(10 * time.Millisecond) {
		conn, err := net.Dial("tcp", address)
		if err == nil {
			_ = conn.Close()

			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server did not start: %v", err)
		}
	}

	return address, func() {
		cancel()
		select {
		case err := <-served:
			if err != nil {
				t.Errorf("Serve: %v", err)
			}
		case <-time.After(stopWithin):
			t.Error("Serve did not return")
		}
	}
}

// Under Laravel's own server the application stops its relay after the
// server, in the two ways the README shows: a tick, or a call once Serve has
// returned. The event the bank already got a 200 for still reaches the
// target; when the time is used up, it is dropped and reported.
func TestTheApplicationStopsTheRelay(t *testing.T) {
	const never = 15 * time.Second // longer than any case waits
	for name, tt := range map[string]struct {
		tick     bool
		shutdown time.Duration // SERVER_SHUTDOWN_TIMEOUT
		limit    time.Duration // of the relay's own stop
		slow     time.Duration // the target's answer
		want     bool
	}{
		"tick, time enough":         {true, stopWithin, 10 * time.Second, 500 * time.Millisecond, true},
		"tick, own limit ends":      {true, stopWithin, time.Second, never, false},
		"tick, shutdown time ends":  {true, time.Second, 10 * time.Second, never, false},
		"after Serve, time enough":  {false, time.Second, 10 * time.Second, 2 * time.Second, true},
		"after Serve, target stuck": {false, stopWithin, time.Second, never, false},
	} {
		t.Run(name, func(t *testing.T) {
			reached, delivered := make(chan struct{}, 1), make(chan struct{}, 1)
			target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				// Read to its end, or the relay's hang-up is not noticed.
				_, _ = io.Copy(io.Discard, r.Body)
				reached <- struct{}{}
				select {
				case <-time.After(tt.slow):
					delivered <- struct{}{}
				case <-r.Context().Done():
				}
			}))
			defer target.Close()
			dropped := make(chan error, 8)
			events, err := relay.New(relay.Options{
				Targets:    []relay.Target{{URL: target.URL}},
				AnyAccount: true,
				OnError:    func(err error) { dropped <- err },
			})
			if err != nil {
				t.Fatal(err)
			}
			stopRelay := func(ctx context.Context) error {
				ctx, cancel := context.WithTimeout(ctx, tt.limit)
				defer cancel()

				return events.Shutdown(ctx)
			}
			var ticks []laravel.Tick
			if tt.tick {
				ticks = []laravel.Tick{{
					Name: "relay:stop", Every: math.MaxInt64, RunOnShutdown: true, Run: stopRelay,
				}}
			}
			conf := laraveltest.Config()
			conf.Server.ShutdownTimeout = tt.shutdown
			bankServer := bank(t, monobanktest.NewAcquiringWebhookSigner(t))
			app, err := laravel.New(laravel.Options{
				Config: conf,
				Logger: slog.New(slog.DiscardHandler),
				Env:    config.NewEnv(env(map[string]string{"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET": webhookSecret})),
				Packages: []laravel.Package{laravelmonobank.New(func(cfg *laravelmonobank.Config) {
					cfg.ClientOptions = append(cfg.ClientOptions, bankServer.Option())
					cfg.PersonalWebhook.OnEvent = onPersonal
					cfg.PersonalWebhook.Relay = events
					cfg.PersonalWebhook.MaxEventAge = 100 * 365 * 24 * time.Hour // the event is a fixed vector
				})},
				Ticks: ticks,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = app.Close() }()
			address, stop := serveApp(t, app)

			req, err := http.NewRequest(http.MethodPost, "http://"+address+personalPath, strings.NewReader(personalBody))
			if err != nil {
				t.Fatal(err)
			}
			req.Header = fromTheBank(http.MethodPost, personalPath, personalBody,
				map[string]string{"X-Sign": personalSign, "X-Key-Id": personalKeyID}).Header
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status %d, want 200", res.StatusCode)
			}
			<-reached
			if events.Stopping() {
				t.Error("the relay stopped before the application did")
			}
			started := time.Now()
			stop()
			if !tt.tick {
				if events.Stopping() {
					t.Error("something else stopped the relay")
				}
				if err := stopRelay(context.Background()); (err == nil) != tt.want {
					t.Errorf("Relay.Shutdown: %v, want no error: %v", err, tt.want)
				}
			}

			if took := time.Since(started); took >= 10*time.Second {
				t.Errorf("the stop took %v", took)
			}
			if !events.Stopping() {
				t.Error("the relay was not stopped")
			}
			if got := len(delivered) == 1; got != tt.want {
				t.Errorf("the target got the event: %v, want %v", got, tt.want)
			}
			if got := len(dropped) > 0; got == tt.want {
				t.Errorf("OnError heard of a dropped event: %v, want %v", got, !tt.want)
			}
		})
	}
}
