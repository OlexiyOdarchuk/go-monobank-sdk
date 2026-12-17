// Package laravelmonobank adds monobank to a Laravel Go application
// (go.laravel.com): clients configured from the environment, the bank's
// webhook routes mounted outside CSRF, startup checks of the credentials,
// and 502 for a request that failed with the bank's error.
//
// List the package in bootstrap/app.go:
//
//	laravel.Options{
//		Packages: []laravel.Package{laravelmonobank.New()},
//	}
//
// and set the variables of the APIs the application uses (see [Config]).
// A handler takes a client from the request:
//
//	func Balance(r *web.Request) *web.Response {
//		client, err := laravelmonobank.From(r).Personal()
//		if err != nil {
//			return web.Fail(err)
//		}
//		info, err := client.ClientInfo(r)
//		if err != nil {
//			return web.Fail(err) // the bank's error answers 502
//		}
//
//		return web.Text(fmt.Sprintf("%d accounts", len(info.Accounts)))
//	}
//
// # Webhooks
//
// Setting a webhook's OnEvent mounts its route as a bare route (no session,
// no CSRF check, no API middleware), handled by the SDK's handler:
//
//	| Route                                        | Handler                   |
//	|----------------------------------------------|---------------------------|
//	| GET, POST /webhooks/monobank/personal/SECRET | webhook.Handler           |
//	| POST /webhooks/monobank/acquiring            | acquiring.WebhookHandler  |
//
// SECRET is MONOBANK_PERSONAL_WEBHOOK_SECRET: a valid signature says that an
// event comes from monobank, not that it is meant for this application, so
// the personal webhook lives at an address that cannot be guessed. The
// address appears in Laravel's request log (at debug level outside local
// development) and in the platform's access logs: keep them private.
//
// The bank gets 200 for an event OnEvent handled or a repeat of one, 401
// for a missing or wrong signature, 500 when OnEvent returned an error (the
// bank then sends the event again), and the other statuses the SDK's
// handlers document. OnEvent's ctx carries the application, so it may use
// [From], the database or the queue. The default deduper keeps ids in the
// process's memory: after a restart a repeat can run OnEvent again, so make
// it safe to repeat, or set a persistent deduper.
//
// When an event triggers something of its own, check what it depends on.
// For a charity event where a donation gets a ticket, that is the jar the
// money came to, the amount and the comment, and the ticket is issued once
// per transaction id.
//
// Покупка частинами has no route here: the SDK has no handler for its
// callback yet. Check it with installment.Client.VerifyCallback in a bare
// route of the application.
package laravelmonobank
