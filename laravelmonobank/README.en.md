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
  `MONOBANK_PERSONAL_TOKEN`, or a webhook route is mounted without its `OnEvent` or its
  variables. The message names the variable, never its value. No call to the bank at
  startup.

## Webhooks

Setting a webhook's `OnEvent` mounts its route as a bare route (no session, no CSRF, no
API middleware), handled by the SDK's handler:

| Route | Handler | Name |
|---|---|---|
| `GET`, `POST /webhooks/monobank/personal/<MONOBANK_PERSONAL_WEBHOOK_SECRET>` | `webhook.Handler` | `monobank.webhooks.personal` |
| `POST /webhooks/monobank/acquiring` | `acquiring.WebhookHandler` | `monobank.webhooks.acquiring` |

The personal webhook's address holds a secret of at least 32 letters and digits
(`openssl rand -hex 32`): a valid signature says an event comes from monobank, not that
it is meant for you. The bank gets 200 for a handled event or a repeat, 401 for a missing
or wrong signature, and 500 when `OnEvent` failed. Without a deduper of your own, an
in-memory one is used, so a repeat after a restart can run `OnEvent` again.

The tag is `laravelmonobank/v0.Y.Z`, where `Y` is Laravel Go's minor version.
