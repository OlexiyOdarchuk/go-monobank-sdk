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
// no CSRF check, no API middleware), handled by the SDK's handler. The last
// segment of the personal and acquiring routes is their path secret, at
// least 32 letters, digits, "-" or "_" (openssl rand -hex 32):
//
//	| Route                                          | Secret                                 | Handler                  |
//	|------------------------------------------------|----------------------------------------|--------------------------|
//	| GET, POST /webhooks/monobank/personal/SECRET   | MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET  | webhook.Handler          |
//	| POST /webhooks/monobank/acquiring/SECRET       | MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET | acquiring.WebhookHandler |
//
// A valid signature says that an event comes from monobank, not that it is
// meant for this application, so a webhook lives at an address that cannot
// be guessed. Any wrong secret is answered 404 with the same body. A method
// the route does not have gets 405 with an Allow header, and OPTIONS gets 200
// with one; both show only that the prefix exists. When the application has
// a fallback route, a GET to any other unknown path gets the fallback's
// answer, so the 404 for a GET with a wrong secret shows that the prefix
// exists too. The routes are registered with a {secret} parameter, so
// route:list, a route conflict at startup and the trace's route name show
// {secret}, not the secret. The full
// address still appears in Laravel's request log (at debug level outside
// local development), in the url.path of a trace, in the platform's access
// logs, in error reports sent to a third-party service and in log lines
// written while a request is handled: keep all of them as private as .env.
//
// [Monobank.PersonalWebhookPath] and [Monobank.AcquiringWebhookPath] return
// the path to give to the bank, as a [WebhookPath]. fmt and slog's text
// handler print it with *** instead of the secret, also inside another
// struct and in an error; slog's JSON handler prints an empty object for it
// inside a struct (see [WebhookPath] for where fmt can only print an
// address). A program that reads fields through reflection can still read
// the secret, so keep the result out of dumps. [WebhookPath.Reveal] returns the real path, for the
// bank only; the application adds the host:
//
//	path, err := laravelmonobank.From(ctx).PersonalWebhookPath()
//	if err != nil {
//		return err // the route is not mounted: the error names the variable
//	}
//	err = client.SetWebHook(ctx, "https://example.com"+path.Reveal())
//
// [PersonalWebhookRoute] and [AcquiringWebhookRoute] build the whole address
// with urls.Route and the secret.
//
// Setting BusinessWebhook.OnEvent mounts POST /webhooks/monobank/business,
// handled by business.WebhookHandler. It has no path secret: the handler
// checks the access token the application issued and the signature.
// [BusinessWebhookRoute] builds the address for business.Client.SaveWebhook
// with urls.Route. The application serves the token endpoint itself, as a
// bare route, for example with business.NewTokenHandler, and gives its
// Tokens method to BusinessWebhook.Tokens; the README has the whole setup.
// An error of the application's functions goes only to
// BusinessWebhook.OnError.
//
// Setting InstallmentCallback.OnEvent mounts POST
// /webhooks/monobank/installment, handled by installment.CallbackHandler;
// give its address as an order's result_callback. It has no path secret: a
// callback is signed with the store's own secret, so one that verifies is
// meant for this store. [InstallmentCallbackRoute] builds the address with
// urls.Route.
//
// The SDK's handler reads the body itself, JSON too, before Laravel parses
// it: a signed body that is not valid JSON, or has a key twice in one
// object, reaches the handler's OnUnparsed
// where it has one, and a request with the right address gets the handler's
// answer. MaxBodyBytes in the webhook's options limits the size (1 MiB unless
// it is set), and BodyTimeout the reading of the whole body: 0 means 10 s, a
// negative value no limit of the handler's own. Laravel's
// SERVER_BODY_TIMEOUT, how long a body may go without new data (60 s by
// default, 0 disables it), applies too, and the earlier one ends the read.
//
// The bank gets 200 for an event OnEvent handled or a repeat of one, 401 for
// a missing or wrong signature (or access token), 500 when OnEvent returned
// an error (the bank then sends the event again), and the other statuses the
// SDK's handlers document. OnEvent's ctx carries the application, so it may
// use [From], the database or the queue. The default deduper keeps the last
// 100 000 keys in the process's memory: after a restart, or once a key was
// evicted as the oldest, a repeat can run OnEvent again, so make it safe to
// repeat, or set a persistent deduper. The installment handler's deduper
// keys a callback by order id, state and sub-state; it is not a protection
// against a replayed callback, whose signature covers no time, so read the
// order's state before acting. The spec does not say whether the bank sends
// a callback again after an error: poll the order's state for a callback
// that did not arrive or failed.
//
// In an acquiring event, match the invoice id against the invoices the
// application created, and check that the amount and currency are the ones
// of that invoice. For an invoice in EUR or USD they may not be: see the
// note at [github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring.WebhookHandlerOptions.OnEvent].
//
// When a personal event triggers something of its own, check what it
// depends on.
// For a charity event where a donation gets a ticket, that is the jar the
// money came to, the amount and the comment, and the ticket is issued once
// per transaction id.
//
// In an installment callback, match the order id against the orders the
// application created and read the state with installment.Client.OrderState:
// on WAITING_FOR_STORE_CONFIRM hand over the goods once per order id, then
// call ConfirmOrder, as the godoc of
// installment.CallbackHandlerOptions.OnEvent says.
//
// # Stopping
//
// Under Laravel's own server set SERVER_SHUTDOWN_TIMEOUT longer than the
// webhooks' EventTimeout: its default of 20 s is less than the default
// EventTimeout of 30 s, so the program would end while OnEvent still runs.
// An accepted event takes at most EventTimeout and 7 s more (3 s of waiting,
// 2 s for the deduper's check, 2 s for its record), or 8.5 s more with a relay
// that has a Record store: 37 s or 38.5 s by default, so 45 is enough.
//
// Behind an http.Server of its own the application stops its relay first,
// if it has one, then the server, then calls [Monobank.WaitForHandlers], and
// closes the application last:
//
//	relayErr := events.Shutdown(relayCtx)
//	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
//	defer cancel()
//	err := errors.Join(relayErr, srv.Shutdown(ctx), mono.WaitForHandlers(ctx), app.Close())
//
// Under Laravel's own server the relay is stopped after the server. An
// application that calls [laravel.App.Serve] does it when Serve has returned,
// before it closes the application:
//
//	err := app.Serve(ctx, ":8080")
//	relayCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
//	defer cancel()
//	err = errors.Join(err, events.Shutdown(relayCtx), app.Close())
//
// [laravel.Run] closes the application itself. Under it call Relay.Shutdown
// in a [laravel.Tick] with RunOnShutdown and an Every of math.MaxInt64, so
// that it runs at no other time, and give it a limit of its own, such as
// 10 s: the tick's context has no deadline, and with a target that is down
// the stop would take the whole SERVER_SHUTDOWN_TIMEOUT. Laravel does not run
// the tick at all when the application's own [laravel.Background] work is
// still running at the end of that timeout; the relay's queue is then lost
// without a report. Otherwise what the relay could not send is dropped and
// reported to its OnError.
package laravelmonobank
