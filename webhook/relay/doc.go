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
// target with nothing to send has none, so an idle relay has none of its
// own (the idle keep-alive connections of its HTTP client have net/http
// goroutines until Shutdown closes them). [Relay.Shutdown] stops them:
// from then on the handler answers every POST 503, so the bank delivers
// it again later, and the queued deliveries get until the context's
// deadline. When it returns, none is left. http.Server.Shutdown does not
// wait for them; call Relay.Shutdown first. OnError runs on the goroutine
// that met the problem, so one that blocks in a delivery keeps Shutdown
// waiting past its context.
//
// Two other parts of the SDK start goroutines of their own, not related
// to a relay: the key cache of the webhook handlers (each fetch is given
// up at its deadline, but a key provider that ignores its context keeps
// its goroutine until it returns) and the sweeper of a KeyedLimiter (only
// with a positive idleTTL), which ends with its Stop. ARCHITECTURE.md
// lists every place, under "Background work".
//
// # Events relayed once
//
//   - Forged events, duplicates the handler's deduper recognizes, and the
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
//
// # HTTP API
//
// [Options.API] switches on the relay's HTTP API, served by
// [Relay.APIHandler] at the root of a host of its own (monobank SDKs drop
// a base URL's path). Programs call it as they call the bank: the same
// X-Token header, so any monobank SDK talks to it unchanged.
//
//	r, err := relay.New(relay.Options{Owner: personal.New(token), API: &relay.APIOptions{
//	    IngressURL:  "https://relay.example/mono/<secret>",
//	    AdminSecret: relay.NewSecret(os.Getenv("RELAY_ADMIN")),
//	    StateFile:   "/var/lib/relay/state.json",
//	}})
//	k, err := r.IssueKey(ctx, relay.KeyRequest{Name: "bot", Scope: relay.Filter{Accounts: []string{jar}}})
//	// give k.Key.Reveal() to the program; the relay cannot show it again
//	go (&http.Server{Addr: ":8443", Handler: r.APIHandler()}).ListenAndServe()
//
// X-Token holds one of three credentials, recognized in this order:
//
//   - A relay key, issued by [Relay.IssueKey] or POST /relay/v1/keys:
//     "mrk_", a 10-character id, "_", 43 characters of 256 random bits.
//     The relay stores its SHA-256 only. A key has a scope, the most its
//     programs may ever receive, a number of targets, and an optional
//     expiry; it may not manage keys.
//   - The admin secret ([APIOptions.AdminSecret]), for the operator: at
//     least 32 characters, kept as its SHA-256.
//   - The account's own monobank token, only with
//     [APIOptions.AccountCheck]: the relay asks the bank's client-info
//     whether the token is the account's. See [AccountCheck].
//
// Secrets are compared in constant time, as SHA-256 digests of equal
// length. A missing X-Token is 401 UNAUTHORIZED, one not accepted 403
// FORBIDDEN. After 10 credentials not accepted within a minute from one
// client address (IPv6 by its /64), the address gets 429 RATE_LIMITED
// with Retry-After until the minute has passed, for everything but a
// valid relay key: a key the relay holds is still accepted, so programs
// that share an address with someone else keep working.
//
// Endpoints so far: GET /relay/v1/info (no credential), GET
// /relay/v1/whoami (any credential), and GET and POST /relay/v1/keys,
// PATCH and DELETE /relay/v1/keys/<id> (the account and the admin). Any
// /bank/* path is 404: a relay never serves the bank's key, which
// targets fetch from the bank. Bodies are JSON of at most 64 KiB, read
// as strictly as filters (an unknown or repeated field is 400
// BAD_REQUEST, a bad scope 400 BAD_FILTER). A key's name is at most 256
// bytes, and its expiresAt at most 253402300799 unix seconds, the end of
// the year 9999. Every answer carries [ProtocolHeader]; an error is the
// bank's {"errCode", "errText"}. The errText for an unknown field of a
// body quotes the field's name, cut to 64 characters.
//
// Successful answers:
//
//	GET    /relay/v1/info       200  {"protocol": "relay/1"}
//	GET    /relay/v1/whoami     200  {"kind", "id", "name", "scope", "maxTargets", "expiresAt"}
//	GET    /relay/v1/keys       200  {"keys": [key, ...]}
//	POST   /relay/v1/keys       200  {"id", "key"}
//	PATCH  /relay/v1/keys/<id>  200  the key
//	DELETE /relay/v1/keys/<id>  204  no body
//
// A key in them is {"id", "name", "scope", "maxTargets", "expiresAt",
// "createdAt", "lastUsedAt"}, without its secret; times are unix seconds,
// null for never. In whoami the admin has "kind", "id" and "name"
// "admin" and "maxTargets" null, the account "account" and 1; both have
// "scope" {} and "expiresAt" null.
//
// Errors:
//
//	400  BAD_REQUEST         the body or a field of it is not accepted
//	400  BAD_FILTER          the scope is not a filter
//	401  UNAUTHORIZED        no X-Token
//	403  FORBIDDEN           the credential is not accepted, or may not do this
//	404  NOT_FOUND           no such endpoint or key; any /bank/* path
//	405  METHOD_NOT_ALLOWED  another method on a known path; Allow lists its methods
//	409  TOO_MANY_KEYS       the relay holds APIOptions.MaxKeys keys
//	429  RATE_LIMITED        too many failed credentials; with Retry-After
//	500  INTERNAL_ERROR      the state file could not be written; nothing changed
//	503  BANK_UNAVAILABLE    the account token could not be checked now; with Retry-After
//	503  SHUTTING_DOWN       Relay.Shutdown was called; every path except /bank/*
//
// Keys are kept in [APIOptions.StateFile], replaced atomically and
// written with mode 0600, or only in memory without one. [New] makes a
// state file that others may read 0600, and fails when it cannot, for
// example because another user owns the file. It also drops the keys that
// have expired by the system clock: with a clock set far ahead at start,
// valid keys are gone from the file at its next write, and with one set
// behind, an expired key works until the clock catches up. Neither the API
// nor anything it reports carries a credential, a key name, a URL path
// or a client address.
package relay
