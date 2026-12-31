# laravelmonobank

[🇺🇦 Українська](README.md) · 🇬🇧 English

monobank for [Laravel Go](https://github.com/laravel/go-framework) (`go.laravel.com`
v0.7): SDK clients from environment variables, webhook routes outside CSRF, startup
checks and 502 for the bank's errors. Needs Go 1.27, as Laravel Go does.

```go
// bootstrap/app.go
laravel.Options{
	Packages: []laravel.Package{laravelmonobank.New()},
}
```

One variable per credential, only for the APIs you use: `MONOBANK_PERSONAL_TOKEN`,
`MONOBANK_ACQUIRING_TOKEN` or `MONOBANK_ACQUIRING_TEST_TOKEN` (a client in
`acquiring.ModeTest`), `MONOBANK_BUSINESS_TOKEN`, and the pair
`MONOBANK_INSTALLMENT_STORE_ID` and `MONOBANK_INSTALLMENT_SECRET`. No variable falls back
to another. A handler gets a client with `laravelmonobank.From(r).Personal()` (and
`Acquiring`, `Business`, `Installment`), which returns an error wrapping
`ErrNotConfigured` when its variables are not set.

- An answer of the bank the SDK did not expect or could not use (an empty one, not JSON, a field
  of another type) answers 502 instead of 500.
- The app does not start when a variable is set but blank, only half of the installment
  pair is set, both acquiring variables are set, `MONOBANK_ACQUIRING_TOKEN` equals
  `MONOBANK_PERSONAL_TOKEN`, a webhook path secret is shorter than 32 characters, or a
  webhook route is mounted without its `OnEvent`, its secret, its variables or its required options. The message names the variable, never its value. No call to the bank at
  startup.

## Webhooks

Setting a webhook's `OnEvent` mounts its route as a bare route (no session, no CSRF, no
API middleware), handled by the SDK's handler:

| Route | Path secret | Handler | Name |
|---|---|---|---|
| `GET`, `POST /webhooks/monobank/personal/<secret>` | `MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET` | `webhook.Handler` | `monobank.webhooks.personal` |
| `POST /webhooks/monobank/acquiring/<secret>` | `MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET` | `acquiring.WebhookHandler` | `monobank.webhooks.acquiring` |
| `POST /webhooks/monobank/business` | none | `business.WebhookHandler` | `monobank.webhooks.business` |
| `POST /webhooks/monobank/installment` | none | `installment.CallbackHandler` | `monobank.webhooks.installment` |

A valid signature says an event comes from monobank, not that it is meant for you, so
the last path segment of the personal and acquiring webhooks is a secret of at least 32 letters, digits, `-` or `_`
(`openssl rand -hex 32`). An `OnEvent` without its secret, or a secret without its
`OnEvent`, stops the start. Any wrong secret gets 404 with the same body. A method the
route does not have gets 405 with an `Allow` header, and `OPTIONS` gets 200 with one;
both show only that the prefix exists. When the application has a fallback route, a
`GET` to any other unknown path gets the fallback's answer, so the 404 for a `GET` with a
wrong secret shows that the prefix exists too. The routes are registered with a
`{secret}` parameter, so `route:list`, a route conflict at startup and the trace's route
name show `{secret}`, not the secret. The full address still appears in Laravel's request log (at debug level
outside local development), in a trace's `url.path`, in the platform's access logs, in
error reports sent to a third-party service and in log lines written while a request is
handled: keep all of them as private as `.env`.

The SDK's handler reads the body itself, JSON too, before Laravel would parse it. So a signed
body that is not valid JSON or has a repeated key reaches `OnUnparsed` (installment has none: the bank gets a 400 and
`OnError` the reason), and a request with the right address gets the handler's answer.
`MaxBodyBytes` in the webhook's options limits the size of a body (1 MiB by default), and
`BodyTimeout` the reading of the whole body: 0 means 10 s, a negative value no limit of the
handler's own. Laravel's `SERVER_BODY_TIMEOUT`, how long a body may go without new data (60 s
by default, 0 disables it), applies too, and the earlier one ends the read.

`laravelmonobank.From(ctx).PersonalWebhookPath()` and `AcquiringWebhookPath()` return the
path to give to the bank for `personal.Client.SetWebHook` or an invoice's `WebHookURL`,
as a `laravelmonobank.WebhookPath`. `fmt` and `slog`'s text handler print it with `***`
instead of the secret, also inside another struct and in an error's text; `slog`'s JSON
handler prints an empty object for it inside a struct. Where `fmt` cannot call methods
(an unexported field, a wrong verb) it prints a pointer's address, not the secret. A program that reads fields through reflection can still read the secret, so
keep the result out of dumps. Only `Reveal()` returns the real path. You add the host.
When the route is not mounted, the error wraps `ErrNotConfigured` and names the
variable:

```go
path, err := laravelmonobank.From(ctx).PersonalWebhookPath()
if err != nil {
	return err
}
err = client.SetWebHook(ctx, "https://example.com"+path.Reveal())
```

`urls.Route(ctx, laravelmonobank.PersonalWebhookRoute, secret)` builds the whole address
with the host.

The corp-api payment webhook is mounted when `cfg.BusinessWebhook.OnEvent` is set;
`SigningSecrets`, `Tokens` and `OnUnparsed` are then required. When only some of the four
are set, the app does not start. It has no path secret: the handler checks the Bearer token
your application issued and the HMAC signature. The route does not need
`MONOBANK_BUSINESS_TOKEN`.

The package does not mount the address where the bank gets its tokens: the application
serves it, most simply with `business.NewTokenHandler`. A Laravel package of your own can
hold both parts, reading the secrets from `.env` and adding `laravelmonobank` itself.

Add `Payments{}` to `laravel.Options.Packages`. If `laravelmonobank.New(…)` is already listed
there, remove it and move its settings into the function below. Laravel runs each package type
once and skips the second one silently: there would be no corp-api route, and the bank would get
a 404.

```go
// app/payments/package.go
type Payments struct{}

func (Payments) Register(app *laravel.Registrar) error {
	env := app.Env()
	tokens, err := business.NewTokenHandler(business.TokenHandlerOptions{
		Credentials: []business.TokenCredentials{{
			Login:       env.String("PAYMENTS_LOGIN"),
			TokenSecret: env.String("PAYMENTS_TOKEN_SECRET"), // at least 32 bytes
		}},
		OnError: reportError,
	})
	if err != nil {
		return err
	}
	app.Bare(func(route *routing.Router, _ *config.Config) {
		route.Post("/webhooks/monobank/business/token", web.WrapHandler(tokens))
	})
	app.Packages(laravelmonobank.New(func(cfg *laravelmonobank.Config) {
		cfg.BusinessWebhook = business.WebhookHandlerOptions{
			SigningSecrets: []string{env.String("PAYMENTS_SIGNING_SECRET")},
			Tokens:         tokens.Tokens,
			OnEvent:        savePayment,
			OnUnparsed:     saveUnparsed,
			OnError:        reportError,
		}
	}))

	return nil
}
```

- The login and both secrets are the same texts as `Login`, `TokenSecret` and
  `SigningSecret` of `business.Client.SaveWebhook`. `urls.Route(ctx,
  laravelmonobank.BusinessWebhookRoute)` gives `HookURL`, and `TokenURL` is the
  address of your token route. The bank asks for a token while `SaveWebhook` runs, so start
  the application with both routes first.
- The token route has to be bare (`app.Bare`), as in the example: in the `web` group CSRF
  would answer the bank 403.
- Store the event in `OnEvent`, and the signed body the SDK could not read in `OnUnparsed`,
  and only then return `nil`: the bank does not repeat an event after a 200. The godoc of
  `business.WebhookEvent` says which payments count as received.
- An error of `Tokens` or of the deduper answers the bank 503, one of `OnEvent` or
  `OnUnparsed` 500. Only `OnError` gets the cause; the package does not log it. It has the
  text of your store's error, so check that it holds no token before you log it.

The installment callback route is mounted when `cfg.InstallmentCallback.OnEvent` is set;
give its address as an order's `result_callback`
(`urls.Route(ctx, laravelmonobank.InstallmentCallbackRoute)`). It has no path secret: a
callback is signed with the store's own secret, so one that verifies is meant for this
store. The installment client checks the signature, so the route needs
`MONOBANK_INSTALLMENT_STORE_ID` and `MONOBANK_INSTALLMENT_SECRET` (or your own
`cfg.InstallmentCallback.Client`). In a callback, match `order_id` against the orders the
application created and read the state with `OrderState`: on
`WAITING_FOR_STORE_CONFIRM` hand over the goods once per `order_id`, then call
`ConfirmOrder`, and if it fails, check the order again. The handler gets an in-memory
deduper keyed by `order_id|state|order_sub_state`, as the other routes do; an `OnEvent`
error releases the key, since otherwise a repeated callback would get 200 without being
handled. It is not a protection against a replayed request: the signature covers no
time, so read the state with `OrderState` before acting. The spec does not say whether
the bank sends a callback again after an error: poll `OrderState` for an order whose
callback did not arrive or failed.

In an acquiring event, compare `invoiceId` with the one your `CreateInvoice` returned,
and check that the amount and currency are the ones of that invoice. An equal `reference`
is not enough. For an invoice in EUR or USD they may not be: see the note at
[`acquiring.WebhookHandlerOptions.OnEvent`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring#WebhookHandlerOptions.OnEvent).

The bank gets 200 for a handled event or a repeat, 401 for a missing or wrong signature,
and 500 when `OnEvent` failed. Without a deduper of your own, an in-memory one of 100,000 keys
is used, so a repeat after a restart, or after its key was evicted as the oldest, can run
`OnEvent` again. With
`MONOBANK_ACQUIRING_TEST_TOKEN` set and `APP_ENV=production`, the app starts and logs a
warning; so it does when `MONOBANK_INSTALLMENT_STORE_ID` and `MONOBANK_INSTALLMENT_SECRET`
are a test store published in the installment spec (sandbox or stage).

## Stopping

Under Laravel's own server (`laravel.Run`, `App.Serve`) one setting is enough: a
`SERVER_SHUTDOWN_TIMEOUT` longer than the webhooks' `EventTimeout`. Its default of 20 s is
less than the default `EventTimeout` of 30 s, so Laravel would end the program while
`OnEvent` still runs.

```ini
SERVER_SHUTDOWN_TIMEOUT=45
```

An accepted event takes at most `EventTimeout` and 7 s more: up to 3 s of waiting, 2 s for
the deduper's check and 2 s for its record; with a relay 4 s more for its `Record`. With the
default `EventTimeout` that is 37 s, or 41 s with a relay. An `OnEvent` that ignores its `ctx`
can take longer. Give a container a grace period a few seconds longer still.

When the application is behind an `http.Server` of its own, call `Monobank.WaitForHandlers`
after its `Shutdown`: over HTTP/2 `Shutdown` does not wait for an event whose connection the
bank has closed. It waits for every mounted route, and when `ctx` ends first, the error names
the handlers that are still busy. The order is (`mono` is what `laravelmonobank.New` returned,
`events` your relay, if you have one, with a context of its own):

```go
relayErr := events.Shutdown(relayCtx)
ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
defer cancel()
err := errors.Join(relayErr, srv.Shutdown(ctx), mono.WaitForHandlers(ctx),
	app.Close()) // closes the database, so last
```

The application stops its relay. If you call `App.Serve` yourself, stop the relay after it and
before `app.Close()`:

```go
err := app.Serve(ctx, ":8080")
relayCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
defer cancel()
err = errors.Join(err, events.Shutdown(relayCtx), app.Close())
```

These 10 s come on top of `SERVER_SHUTDOWN_TIMEOUT`: count them in a container's grace period.

`laravel.Run` closes the application itself, so under it call `Relay.Shutdown` in a `Tick` of
your own:

```go
laravel.Options{
	Ticks: []laravel.Tick{{
		Name:          "relay:stop",
		Every:         math.MaxInt64, // only when the program stops
		RunOnShutdown: true,
		Run: func(ctx context.Context) error {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()

			return events.Shutdown(ctx)
		},
	}},
}
```

It needs the limit of its own: the `ctx` of this `Tick` has no deadline, so with a target that
is down the stop would take the whole `SERVER_SHUTDOWN_TIMEOUT`. The `Tick` runs within that
time, after the server. If your own `laravel.Background` work is still running at the end of
it, Laravel does not run the `Tick` at all, and the relay's queue is lost without a report. It
is lost the same way when nothing stops the relay.

Either way the server stops first, and until then the relay still accepts events. Then the
relay sends its queue; what it could not send it drops and reports to the relay's `OnError`.
The bank does not repeat those events, as it got a 200. A `GET /relay/v1/events/next` that
waits for an event holds the server's stop for up to 25 s.

## Versions

The tag is `laravelmonobank/v0.Y.Z`, where `Y` is Laravel Go's minor version.
