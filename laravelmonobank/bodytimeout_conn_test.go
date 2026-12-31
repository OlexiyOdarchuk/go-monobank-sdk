package laravelmonobank_test

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
)

// Laravel reads a JSON body before the handler, and leaves one of another
// type to it. Whoever reads, the read ends at the earlier of the limits that
// apply, and the answer is 408.
func TestABodyThatStopsArriving(t *testing.T) {
	const short, long = 150 * time.Millisecond, time.Minute
	for name, tt := range map[string]struct {
		contentType    string
		laravel, route time.Duration
	}{
		"JSON, Laravel's limit":                 {"application/json", short, long},
		"another type, Laravel's limit first":   {"text/plain", short, long},
		"another type, the handler's first":     {"text/plain", long, short},
		"another type, the handler's only":      {"text/plain", 0, short},
		"another type, no limit of the handler": {"text/plain", short, -1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := bank(t, monobanktest.NewAcquiringWebhookSigner(t))
			conf := laraveltest.Config()
			conf.Server.BodyTimeout = tt.laravel
			app, err := laravel.New(laravel.Options{
				Config: conf,
				Logger: slog.New(slog.DiscardHandler),
				Env:    config.NewEnv(env(map[string]string{"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET": webhookSecret})),
				Packages: []laravel.Package{laravelmonobank.New(func(cfg *laravelmonobank.Config) {
					cfg.ClientOptions = append(cfg.ClientOptions, fake.Option())
					cfg.PersonalWebhook.BodyTimeout = tt.route
					cfg.PersonalWebhook.OnEvent = func(context.Context, *webhook.Response) error { return nil }
				})},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = app.Close() }()
			srv := httptest.NewServer(app)
			defer srv.Close()

			conn, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			// Far below the long limit.
			if err := conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
				t.Fatal(err)
			}
			_, err = io.WriteString(conn, "POST "+personalPath+" HTTP/1.1\r\nHost: example.com\r\n"+
				"Content-Type: "+tt.contentType+"\r\nX-Sign: "+personalSign+"\r\nX-Key-Id: "+personalKeyID+"\r\n"+
				"Content-Length: 100\r\n\r\n{")
			if err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusRequestTimeout {
				t.Errorf("got status %d, want 408", resp.StatusCode)
			}
		})
	}
}
