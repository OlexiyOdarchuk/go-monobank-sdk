# laravelmonobank

[🇺🇦 Українська](README.md) · 🇬🇧 English

monobank for [Laravel Go](https://github.com/laravel/go-framework) (`go.laravel.com`
v0.4): SDK clients from environment variables, webhook routes outside CSRF, startup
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

- An answer of the bank the SDK did not expect answers 502 instead of 500.
- The app does not start when a variable is set but blank, only half of the installment
  pair is set, both acquiring variables are set, `MONOBANK_ACQUIRING_TOKEN` equals
  `MONOBANK_PERSONAL_TOKEN`, a webhook path secret is shorter than 32 characters, or a
  webhook route is mounted without its `OnEvent`, its secret or its variables. The message names the variable, never its value. No call to the bank at
  startup.

## Webhooks

Setting a webhook's `OnEvent` mounts its route as a bare route (no session, no CSRF, no
API middleware), handled by the SDK's handler:

| Route | Path secret | Handler | Name |
|---|---|---|---|
| `GET`, `POST /webhooks/monobank/personal/<secret>` | `MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET` | `webhook.Handler` | `monobank.webhooks.personal` |
| `POST /webhooks/monobank/acquiring/<secret>` | `MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET` | `acquiring.WebhookHandler` | `monobank.webhooks.acquiring` |
| `POST /webhooks/monobank/installment` | none | `installment.CallbackHandler` | `monobank.webhooks.installment` |

A valid signature says an event comes from monobank, not that it is meant for you, so
the last path segment of the personal and acquiring webhooks is a secret of at least 32 letters, digits, `-` or `_`
(`openssl rand -hex 32`). An `OnEvent` without its secret, or a secret without its
`OnEvent`, stops the start. A wrong secret gets 404, as a path no route has. The routes
are registered with a `{secret}` parameter, so `route:list`, a route conflict at startup
and the trace's route name show `{secret}`, not the secret. The full address still
appears in Laravel's request log (at debug level outside local development), in a
trace's `url.path` and in the platform's access logs: keep them private. Build the
address with `urls.Route(ctx, laravelmonobank.PersonalWebhookRoute, secret)`.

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

In an acquiring event, match `invoiceId` against the invoices the application created,
and check that the amount and currency are the ones of that invoice.

The bank gets 200 for a handled event or a repeat, 401 for a missing or wrong signature,
and 500 when `OnEvent` failed. Without a deduper of your own, an in-memory one is used,
so a repeat after a restart can run `OnEvent` again. With
`MONOBANK_ACQUIRING_TEST_TOKEN` set and `APP_ENV=production`, the app starts and logs a
warning; so it does when `MONOBANK_INSTALLMENT_STORE_ID` and `MONOBANK_INSTALLMENT_SECRET`
are a test store published in the installment spec (sandbox or stage).

The tag is `laravelmonobank/v0.Y.Z`, where `Y` is Laravel Go's minor version.
