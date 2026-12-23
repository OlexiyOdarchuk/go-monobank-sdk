// Package relay passes the personal webhook events a [webhook.Handler]
// verified on to other programs (protocol relay/1, shared with
// monobank-rs: both SDKs relay the same events in the same way).
//
// monobank keeps one webhook URL per personal token, and people run more
// than one program on one account: a budget app, a notifier, a ticket
// desk of a charity event. The handler that receives the bank's events
// forwards them, each to the targets whose [Filter] lets it through:
//
//	r, err := relay.New(relay.Options{
//	    Owner: personal.New(token), // whose events: the owner's accounts and jars
//	    Targets: []relay.Target{
//	        {URL: "https://budget.example/mono/<secret>", Filter: relay.Filter{Direction: relay.Credit}},
//	        {URL: "http://tickets:8080/hook", AllowInsecure: true},
//	    },
//	})
//	h, err := webhook.NewHandler(ctx, webhook.Options{Keys: bank.New(), OnEvent: onEvent, Relay: r})
//	mux.Handle("/mono/<secret>", h)
//	// When the program stops, before http.Server.Shutdown:
//	err = r.Shutdown(ctxWithDeadline)
//
// # What a target gets
//
// The bank's request as it came: the body byte for byte, with the bank's
// X-Sign and X-Key-Id, so a target checks the event against the bank's
// own key exactly as if the bank had sent it, and any receiver that
// checks the bank's signature (a [webhook.Handler] among them) works as a
// target unchanged. The relay cannot forge or change an event. It sends
// Content-Type: application/json, X-Sign, X-Key-Id, [HopsHeader] and
// User-Agent: monobank-relay/<version>, plus what the HTTP library adds
// (Host, Content-Length; another library may add Accept or
// Accept-Encoding), and a target must not depend on the presence or
// absence of those. A target must fetch the bank's key from
// https://api.monobank.ua ([bank.Client]), never from a relay.
//
// Filters read that body too, not what [webhook.Parse] makes of it. An
// event the bank signed that the SDK cannot parse (a field null, a
// fractional amount, a key repeated) still goes to the targets whose
// filter does not test the broken key; the body only has to follow the
// JSON grammar, and a broken value no filter reads (invalid UTF-8, a
// lone surrogate, a huge number, deep nesting) does not hide the rest,
// before the handler gives it to webhook.Options.OnUnparsed; the bank's
// redeliveries of it are not relayed again. [Target.Match] gets only
// events the SDK parsed.
//
// The targets see the personal data in the events their filter lets
// through: say so to whoever runs them.
//
// # Whose events
//
// A token's webhook also carries events of accounts that are not the
// owner's: a card someone shared with the owner, another person's jar,
// auxiliary jars.
// A relay passes on only the events of the owner's own accounts and jars
// (read from client-info with [Options.Owner] when an event names an
// account not known yet, at most once a minute) and of the ids in
// [Options.Accounts]. [Options.AnyAccount] passes on all of them. Targets
// without any of the three are refused by [New]. The account is
// data.account, read from the body as the filters read it. An event of
// another account, and one without a readable account (missing,
// repeated, not a string, empty; any type but StatementItem), is still
// handled by the handler as usual, but not relayed (AnyAccount relays
// both) and causes no read.
//
// When client-info cannot be read, the event is not relayed and is still
// answered 200 (an error answer counts toward the bank switching the
// webhook off), so the bank never delivers it again. The relay waits for
// client-info at most until 3 s after the delivery arrived. The reads
// share the token's limit of one client-info call a minute: if your
// program read client-info less than a minute ago, the relay's read is
// refused, and for up to a minute no event of an account not known yet is
// relayed, the owner's included. When no event may be missed, list the
// owner's ids in Accounts too: listed ids need no read. Give Owner a
// personal.Client of its own, not one whose rate limiter your program
// shares. An id a read did not list is remembered as someone else's (the
// last 1024 of them), so a shared card does not cost a read a minute.
//
// # Delivery
//
//   - A POST with 5 s for the connection, TLS and the status line; the
//     answer's body is read up to 4 KiB and dropped.
//   - 2xx is delivered. A network error, a timeout, 408, 429 or 5xx is
//     tried again: the second attempt 60 s after the first ended, the
//     third 600 s after the second (the bank's own timing). Any other
//     answer, a redirect included, or a third failure drops the event for
//     that target, reported to [Options.OnError] with the target's host.
//   - At most 4 deliveries in flight per target, in no particular order
//     (the bank promises none either), and at most 1024 waiting; past
//     that the oldest is dropped.
//   - Redirects are never followed, and the proxies of the environment
//     (HTTP_PROXY, HTTPS_PROXY) are never used.
//   - Targets are in your code, so they are trusted: any address, https,
//     or plain http to this machine or with [Target.AllowInsecure].
//
// The queue is in memory: deliveries not sent when the process stops are
// lost.
//
// # Background work
//
// A relay starts goroutines: a target with deliveries queued or due has
// one goroutine that sends them, and one more per delivery in flight; a
// target with nothing to send has none, so an idle relay has none.
// [Relay.Shutdown] stops them: from then on the handler answers every
// POST 503, so the bank delivers it again later, and the queued
// deliveries get until the context's deadline. When it returns, none is
// left. http.Server.Shutdown does not wait for them; call Relay.Shutdown
// first. OnError runs on the goroutine that met the problem, so one that
// blocks in a delivery keeps Shutdown waiting past its context.
//
// Two other parts of the SDK start goroutines of their own, not related
// to a relay: the key cache of the webhook handlers (each fetch ends on
// its result or its deadline) and the sweeper of a KeyedLimiter (only
// with a positive idleTTL), which ends with its Stop. ARCHITECTURE.md
// lists every place, under "Background work".
//
// # Events relayed once
//
//   - Forged events, duplicates the handler's deduper recognises, and the
//     bank's validation GET are never relayed.
//   - If OnEvent fails, the handler answers 500 and releases the event, so
//     the bank's redelivery runs OnEvent again; that redelivery is not
//     relayed again. The relay records the events it queued under
//     "relay|<data.account>|<statementItem.id>", as monobank-rs keys
//     them, so the two events of a transfer between the owner's accounts
//     are told apart even with one id ("relay|sha256:<hex of the body>"
//     for an event without an id, or one the SDK could not parse): in
//     memory (the last 10 000), and in [Options.Record] when set.
//   - A handler with a relay ignores events older than
//     [webhook.Options.MaxEventAge] (24 h unless set): answered 200, not
//     processed, not relayed. So someone who captured a signed event
//     cannot replay it after the record forgot it. Keep the keys in
//     Record at least that long.
//   - The record is replay protection, not a delivery guarantee: an event
//     is recorded once it is queued, and the queue is in memory. If the
//     process stops before the targets got it, they may never get it.
//     A persistent Record then keeps the bank's redelivery (if any) from
//     reaching them; the in-memory one has forgotten the event and relays
//     it again. On a planned stop call Shutdown, which drains the queue.
//   - [HopsHeader] counts the relays an event went through: absent is 0,
//     and a relay sends the value it got plus one. A malformed value, or
//     one of 4 or more, means the event is processed here and not
//     relayed, so relays pointed at each other cannot loop.
//
// # Filters
//
// A [Filter] is written in code or read from JSON with
// [Filter.UnmarshalJSON], which refuses what the protocol refuses: an
// unknown field, a key that appears twice, null, a list with no values,
// a value out of range. A typo therefore never widens what a program
// receives.
package relay
