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
//	if err != nil {
//	    return err
//	}
//	h, err := webhook.NewHandler(ctx, webhook.Options{Keys: bank.New(), OnEvent: onEvent, Relay: r})
//	if err != nil {
//	    return err
//	}
//	mux.Handle("/mono/<secret>", h)
//	// When the program stops, before http.Server.Shutdown:
//	if err := r.Shutdown(ctxWithDeadline); err != nil {
//	    log.Print(err)
//	}
//
// Give Relay.Shutdown and http.Server.Shutdown a context with a timeout
// each. The grace period of a container has to be longer than the sum of
// the two. The defaults are too short: Docker gives 10 s (docker stop
// --timeout, stop_grace_period), Kubernetes 30 s
// (terminationGracePeriodSeconds). The example of [New] stops on SIGTERM
// this way.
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
// [Options.Accounts]. [Options.AnyAccount] passes on all of them. The rule
// covers every target, also one registered over the HTTP API, so [New]
// refuses targets or an API without any of the three. The account is
// data.account, read from the body as the filters read it. An event of
// another account, and one without a readable account (missing,
// repeated, not a string, empty; any type but StatementItem), is still
// handled by the handler as usual, but not relayed (AnyAccount relays
// both) and causes no read.
//
// An event of an account the relay knows to be the owner's is relayed
// however late it is, also while client-info is being read. An event is not
// relayed when it cannot be told in time whose account it is:
//
//   - 3 s have passed since it arrived, which a slow body or a wait for the
//     bank's key may have taken already: the relay waits no longer. It
//     starts no read with less than 100 ms of the 3 s left;
//   - client-info could not be read, or its answer had no accounts;
//   - client-info was read less than a minute ago, and the account was not in
//     it, or that read failed. It may be a jar made since.
//
// Such an event is still answered 200 (an error answer counts toward the
// bank switching the webhook off), so the bank never delivers it again, and
// [Options.OnError] gets one report for it, without the account's id. An
// event of an account known to be someone else's is not reported: an id a
// read did not list is remembered (the last 1024 of them), so a shared card
// does not cost a read a minute either. A shared card the relay has not met
// yet can give a report for each event, until the next read a minute later
// at most. Once [Relay.Shutdown] has been called, an event of an unknown
// account is refused with 503 instead, for the next instance, and not
// reported. An id once listed stays the owner's, also when a later
// client-info lacks it.
//
// A read may take 5 s, and with a *personal.Client it is one request, not
// repeated when it fails. It goes on when its event no longer waits: a late
// answer serves the events that come after it. When it fails, the reports
// of the events that wait for it, and of those that come within the minute,
// wrap the reason. If none does, the reason is not reported.
//
// The reads share the token's limit of one client-info call a minute: if
// your program read client-info less than a minute ago, the relay's read is
// refused, and for up to a minute no event of an account not known yet is
// relayed, the owner's included. When no event may be missed, list the
// owner's ids in Accounts too: listed ids need no read. Give Owner a
// personal.Client of its own, not one whose rate limiter your program
// shares.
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
//   - Targets in your code are trusted: any address, https, or plain
//     http to this machine or with [Target.AllowInsecure]. Those
//     registered over the HTTP API have the rules under "Targets over
//     HTTP".
//
// The queue is in memory: deliveries not sent when the process stops are
// lost.
//
// # Background work
//
// A relay starts goroutines: a target with deliveries queued or due has
// one goroutine that sends them, and one more per delivery in flight; while
// a target registered over HTTP or adopted is being connected to, there is
// one per address tried, and all end with the connection; a read of the
// owner's client-info has one, cancelled after 5 s or by Shutdown; a
// target with nothing to send has none, so an idle relay has none of its
// own (the idle keep-alive connections of its HTTP client have net/http
// goroutines until Shutdown closes them). [Relay.Shutdown] stops them:
// from then on the handler answers every POST 503, so the bank delivers
// it again later, and the queued deliveries get until the context's
// deadline. When it returns, none is left, except the read of client-info
// if ClientInfo of [Options.Owner] ignores its context: Shutdown waits for
// it no longer than its own context lasts. http.Server.Shutdown does not
// wait for them; call Relay.Shutdown first. OnError runs on the goroutine
// that met the problem, so one that blocks in a delivery keeps Shutdown
// waiting past its context, and one that waits for Shutdown there may
// never return. Shutdown calls OnError itself for what it dropped: one
// that blocks there holds it up, and one that calls Shutdown again without
// a deadline never returns. Shutdown does not wait for one called by
// Forward, by a request to the HTTP API, or by IssueKey, UpdateKey,
// RevokeKey or AdoptExisting. With [APIOptions.AccountCheck] there is one
// timer per account token checked, whose callback drops the token's
// client-info from memory after 60 s; Shutdown stops these too. A pull
// that waits does so on its request's goroutine; Shutdown answers it.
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
//     them. monobank support (December 2026) said a transaction id is
//     unique across the client's accounts ("every value is unique"), so
//     the id alone identifies a transaction; the account stays in the key
//     for monobank-rs compatibility. An event without an id, or one the
//     SDK could not parse, is keyed by "relay|sha256:<hex of the body>".
//     The record is kept in memory (the last 10 000), and in
//     [Options.Record] when set. An event that nobody needs any more when it
//     is to be queued, because the targets or keys changed meanwhile, is not
//     recorded.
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
//     and a relay sends the value it got plus one. A malformed value (not
//     a decimal number of at most 9 digits), or one of 4 or more, means
//     the event is processed here and not relayed, so relays pointed at
//     each other cannot loop. When the event comes again, verified and with
//     a smaller value, it is relayed, once, and OnEvent does not run
//     again. The last 10 000 such events are remembered, in memory only,
//     so not after a restart nor in another process.
//   - Connect applications to one relay directly, not through a chain of
//     relays.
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
//	bankClient := personal.New(token)
//	r, err := relay.New(relay.Options{Owner: bankClient, API: &relay.APIOptions{
//	    IngressURL:  "https://relay.example/mono/<secret>",
//	    AdminSecret: relay.NewSecret(os.Getenv("RELAY_ADMIN")),
//	    StateFile:   "/var/lib/relay/state.json",
//	}})
//	if err != nil {
//	    return err
//	}
//	k, err := r.IssueKey(ctx, relay.KeyRequest{Name: "bot", Scope: relay.Filter{Accounts: []string{jar}}})
//	if err != nil {
//	    return err
//	}
//	// give k.Key.Reveal() to the program; the relay cannot show it again:
//	// personal.New(key, monobank.WithBaseURL("https://api.relay.example"))
//	go func() {
//	    err := (&http.Server{Addr: ":8443", Handler: r.APIHandler()}).ListenAndServe()
//	    log.Print(err)
//	}()
//
// X-Token holds one of three credentials, recognized in this order:
//
//   - A relay key, issued by [Relay.IssueKey] or POST /relay/v1/keys:
//     "mrk_", a 10-character id, "_", 43 characters of 256 random bits.
//     The relay stores its SHA-256 only. A key has a scope, the most its
//     programs may ever receive, a number of targets, and an optional
//     expiry; it manages its own targets, and no keys. Its targets are
//     removed, with what they have queued, when it is revoked or expires.
//   - The admin secret ([APIOptions.AdminSecret]), for the operator: at
//     least 32 ASCII characters, with no space at either end and no control
//     character, kept as its SHA-256. Without it the admin's targets are
//     paused at the next start; a new value leaves them as they are, so
//     delete by hand any that were added with a leaked secret.
//   - The account's own monobank token, only with
//     [APIOptions.AccountCheck]: the relay asks the bank's client-info
//     whether the token is the account's. A 401 or 403 from the bank
//     refuses it; a 403 with an HTML page, or another body that is not
//     JSON, does not: the bank then counts as unavailable, and until its
//     Retry-After has passed (5 s to 5 minutes) the relay asks about no
//     token, and one it has no kept answer about gets 503. A value that
//     cannot be a monobank token is refused without asking the bank. See
//     [AccountCheck].
//
// Secrets are compared in constant time, as SHA-256 digests of equal
// length. A missing X-Token is 401 UNAUTHORIZED, one not accepted 403
// FORBIDDEN. After 10 credentials not accepted within a minute from one
// client address (IPv6 by its /64), the address gets 429 RATE_LIMITED
// with Retry-After until the minute has passed, for everything but a
// valid relay key: a key the relay holds is still accepted, so programs
// that share an address with someone else keep working.
//
// GET /relay/v1/info needs no credential. The endpoints for keys, and
// POST /relay/v1/targets, are for the account and the admin, and GET
// /relay/v1/events/next for relay keys; the others take any
// credential. Any /bank/* path is 404: a relay never serves the bank's
// key, which targets fetch from the bank. Bodies are JSON of at most
// 64 KiB, read as strictly as filters (an unknown or repeated field is 400
// BAD_REQUEST, a bad scope or filter 400 BAD_FILTER). A key's name is at
// most 256 bytes, and its expiresAt at most 253402207200 unix seconds
// (9999-12-30T22:00:00Z). Every answer of the handler carries [ProtocolHeader]; an
// error is the bank's {"errCode", "errText"}. The errText for an unknown
// field of a body or a filter quotes the field's name as a JSON string,
// cut to 64 characters. The characters that are not drawn as themselves
// are written as JSON escapes too (\uXXXX, lowercase hex, four digits, and
// a pair of surrogates above U+FFFF, as \udb40\udc01 for U+E0001): the
// controls with DEL and the C1 controls, U+2028 and U+2029, the
// Default_Ignorable_Code_Point characters such as zero-width characters,
// bidirectional controls, variation selectors and tag characters, and the
// interlinear annotation characters U+FFF9 to U+FFFB. It is the set that
// the text of a bank error is escaped by, so the text is unambiguous and
// on one line. A path with a malformed percent escape (such as
// /relay/v1/%zz) does not reach the handler: [net/http.Server] refuses it
// itself, over HTTP/1.1 with 400 in plain text without [ProtocolHeader],
// over HTTP/2 by resetting the stream.
//
// Successful answers:
//
//	POST   /personal/webhook       200  no body
//	GET    /personal/client-info   200  as the bank's
//	GET    /relay/v1/info          200  {"protocol": "relay/1", "features": ["pull"]}
//	GET    /relay/v1/whoami        200  {"kind", "id", "name", "scope", "maxTargets", "expiresAt"}
//	GET    /relay/v1/targets       200  {"targets": [target, ...]}
//	POST   /relay/v1/targets       200  the target
//	PATCH  /relay/v1/targets/<id>  200  the target
//	DELETE /relay/v1/targets/<id>  204  no body
//	GET    /relay/v1/keys          200  {"keys": [key, ...]}
//	POST   /relay/v1/keys          200  {"id", "key"}
//	PATCH  /relay/v1/keys/<id>     200  the key
//	DELETE /relay/v1/keys/<id>     204  no body
//	GET    /relay/v1/events/next   200  an event as the bank sent it; 204 when there is none
//	                                    (see "Pulling events")
//
// A key in them is {"id", "name", "scope", "maxTargets", "expiresAt",
// "createdAt", "lastUsedAt"}, without its secret; times are unix seconds,
// null for never. In whoami the admin has "kind", "id" and "name"
// "admin" and "maxTargets" null, the account "account" and 1; both have
// "scope" {} and "expiresAt" null.
//
// A target is {"id", "url", "filter", "owner", "paused", "createdAt",
// "lastSuccessAt", "failingSince", "queued", "dropped"}. Its owner is the
// id of a key, "account", "admin", "static" (from [Options.Targets]) or
// "adopted" (by [Relay.AdoptExisting]). A key sees its own targets only,
// the account and the admin all of them; another's is 404.
//
// Errors:
//
//	400  BAD_REQUEST               the body, a field of it, the target's URL or the query of a
//	                               pull is not accepted
//	400  BAD_FILTER                the scope or the filter is not a filter
//	401  UNAUTHORIZED              no X-Token
//	403  FORBIDDEN                 the credential is not accepted, or may not do this
//	403  OUT_OF_SCOPE              no event can pass both the filter and the key's scope
//	404  NOT_FOUND                 no such endpoint, key or target; any /bank/* path
//	405  METHOD_NOT_ALLOWED        another method on a known path; Allow lists its methods
//	408  BAD_REQUEST               the body did not arrive whole: the connection broke,
//	                               its chunks are badly framed, or it took longer
//	                               than APIOptions.BodyTimeout
//	409  KEY_FULL                  a key with more than one slot has them all taken
//	409  PULL_IN_PROGRESS          the key already has a pull waiting; with Retry-After: 1
//	409  TOO_MANY_KEYS             the relay holds APIOptions.MaxKeys keys
//	409  TOO_MANY_TARGETS          the relay holds APIOptions.MaxTargets targets
//	422  TARGET_CHECK_FAILED       the target did not answer the GET with 200 within 5 s
//	422  TARGET_ADDRESS_FORBIDDEN  the target's URL breaks the address rules
//	429  RATE_LIMITED              too many failed credentials, or URLs to validate; with
//	                               Retry-After
//	500  INTERNAL_ERROR            the state file could not be written; nothing changed
//	503  BANK_UNAVAILABLE          the account token could not be checked, or its client-info
//	                               read, now; with Retry-After; not a failed credential (see
//	                               [AccountCheck])
//	503  SHUTTING_DOWN             Relay.Shutdown was called; every path except /bank/*
//
// # Targets over HTTP
//
// A program registers its webhook as at the bank, POST /personal/webhook
// with {"webHookUrl"} and optionally "filter": the monobank SDKs do it
// with the relay's address as their base URL. Each credential has slots:
// a relay key its maxTargets (1 unless set), the account one, the admin
// any number.
//
//   - With one slot, a new URL takes the place of the old one, as at the
//     bank; the old one gets the events until the change is saved, and
//     what it still has queued then is dropped and reported. An event that
//     comes meanwhile is queued for exactly one of the two, which does not
//     mean delivered: one queued for the old URL and not sent before the
//     save is dropped with its queue, not moved to the new URL. With more,
//     it takes a free slot.
//   - The same URL again without a filter keeps the filter it has, so a
//     program that sets its webhook at each start does not widen it.
//   - An empty URL empties the credential's slots.
//   - GET /personal/client-info has the URL in the first slot as
//     webHookUrl. For a key and the admin the rest is empty but for the id
//     and the name; the account gets the bank's client-info, at most 60 s
//     old, with that member replaced.
//
// The Go client sends the filter with personal.Client.SetWebHookWithFilter.
// It takes the filter as JSON, here a [Filter] marshaled by encoding/json. A
// plain bank does not know the field, so call it only on a relay:
//
//	filter, err := json.Marshal(relay.Filter{Direction: relay.Credit})
//	if err != nil { return err }
//	cli := personal.New(key, monobank.WithBaseURL("https://api.relay.example"))
//	err = cli.SetWebHookWithFilter(ctx, "https://budget.example/mono/<secret>", filter)
//
// [Filter.Validate] checks the rules of a filter before it is sent;
// json.Marshal of a Filter does not. A filter the relay does not accept is
// 400 BAD_FILTER, one outside the key's scope 403 OUT_OF_SCOPE, and no
// target is added; the client returns the relay's answer as a
// *monobank.APIError with the code in its ErrorCode. To the same address,
// SetWebHook without a filter keeps the filter the relay has, so a program
// that sets its webhook at each start does not widen it; to receive every
// event again, send the zero filter {} with SetWebHookWithFilter.
//
// A target gets the events that pass the rule of "Whose events", its
// key's scope and its own filter. POST /relay/v1/targets with {"url",
// "filter"} adds a target of the account or the admin that takes no slot.
// PATCH /relay/v1/targets/<id> changes "filter" or "paused"; a paused
// target gets nothing, and nothing is queued for it: what it had queued is
// dropped. Changes of targets from [Options.Targets] last until the
// process ends.
//
// A URL has to be https, on port 443 or above 1024, without user info,
// not IngressURL (however its path is spelled, with any query), and its
// host must have only globally reachable addresses, which is checked on
// every connection, all of them before the first is tried. When an address
// has not answered after 300 ms, the next one is tried beside it, and the
// first connection made is used. A URL that may be read as another address, with a path
// segment "." or ".." for example (also written with %2e), is refused too.
// With [APIOptions.AllowPrivateTargets] the account and
// the admin may register other addresses, a key may not. Before a target
// is saved it is sent a GET, as the bank does, and must answer 200 itself:
// redirects are not followed. No error quotes a URL or what a target
// answered. A credential has one such GET in progress at most and 10 a
// minute, and the whole relay 16 in progress; past that the answer is 429
// RATE_LIMITED, which does not count as a failed credential.
//
// While the removal of a target or the revocation of a key is being saved,
// matching events still enter the queues, under the usual limits, but no
// new send starts; a delivery taken for a send that did not start goes back
// to its place in the queue. Once the change is saved, alone or together
// with another, the queues are dropped. If it cannot be saved, also because
// Shutdown was called, the target stays, a revoked key works again, and the
// deliveries go on. See [Relay.RevokeKey].
//
// The queue of a target that is removed, replaced by another URL or paused,
// or whose key is revoked or expires, is dropped with one report to
// [Options.OnError] if it had events: the target's id, their number and the
// reason. For an expired key that is at the next change of a key or target,
// or when the next delivery to the target is due. Deliveries in flight at
// that moment are not in the number, because they may still succeed; one
// that fails is not tried again, and is a report of its own.
//
// An event queued before its target's filter or its key's scope was changed
// is asked about again when its next attempt is due. If they no longer let
// it through it is dropped; if they were widened again by then it is sent.
// The dropped ones are summed up for the target by reason, the filter or the
// scope, and reported to [Options.OnError] when the target has nothing
// queued or in flight any more, when its queue is dropped as above, or by
// Shutdown: usually one report for a change. A target that is never idle
// reports later, with the first attempt that ends 605 s or more after the
// first drop; [TargetStatus.Dropped] is right at once.
//
// A target in the state file that the options no longer allow does not
// stop [New]: it is paused, reported to [Options.OnError] with its id and
// owner, and listed as paused, so that its owner can delete it. To unpause
// it, or to register its URL again, is refused with the error a new
// registration gets until it is allowed; then either brings it back.
//
// A target registered over HTTP or adopted is removed, with a report to
// [Options.OnError], at the first failed attempt more than
// [APIOptions.FailureTTL] (24 hours) after it began to fail, if at least
// three events have been given up for it since then. The attempts of one
// event count once, and an event lost to a pause, a full queue or Shutdown
// does not count. A paused target is not removed, and an attempt that began
// before a pause and fails after it began does not count. One that gets no
// events is not failing. Both the time and the events count anew after a
// success, once it has answered the GET of a new registration, or is no longer
// paused; the events also after a restart.
//
// [Relay.AdoptExisting] puts the relay in front of a program that has the
// account's webhook already, and keeps that program as a target. When it
// is unknown whether the bank switched, also when an earlier attempt may
// have taken effect, the target stays and the call can be made again; when
// the bank refused, or the client sent nothing, the target is undone, unless
// the relay had it before the call. If the
// program sets its own URL at the bank again, the relay gets no more
// events: give it a relay key and the relay's address, and check
// [Relay.BankWebhookPointsHere] now and then.
//
// # Pulling events
//
// A program that cannot accept connections, such as an app on a phone or a
// device behind NAT, asks the relay for its events with a relay key of its
// own:
//
//	GET /relay/v1/events/next?after=<cursor>&wait=<0..25>
//
// It gets one event per request, still signed by the bank: 200 with the
// body byte for byte, the bank's X-Sign and X-Key-Id, and
// X-Mono-Relay-Cursor. The program checks the signature as it would for a
// webhook, with the key from https://api.monobank.ua. When no event comes
// within wait seconds (0 without the parameter) the answer is 204, with the
// cursor for the next request. A relay that can do this has "pull" in
// "features" of GET /relay/v1/info.
//
//   - Asking with a cursor in after acknowledges the events up to it, and
//     only that does: the same event is answered until then. So an event is
//     delivered at least once. Keep the cursor once the event is processed,
//     and skip repeats by the event's id. A request without after
//     acknowledges nothing and gets the oldest event.
//   - The relay keeps events for a key from its first request on: those that
//     pass the rule of "Whose events" and the key's scope, which is asked
//     again when the event is pulled. They are in memory only, at most 1024
//     per key and [APIOptions.MaxPullBytes] (64 MiB) of bodies over all
//     keys; past either the oldest go first. They are dropped with the key,
//     after 24 h without a request, and at Shutdown. What is dropped is
//     reported to [Options.OnError] with the key's id, the number of events
//     and the reason.
//   - The cursor is "<epoch>.<seq>": 16 characters that change when the
//     relay starts to keep events for the key anew, such as after a restart,
//     and the number of the event, from 1 without gaps. Another epoch than
//     the one sent, a gap in the numbers, or a 204 whose cursor is above
//     after means that events may have been dropped: read the statement
//     once to catch up. A gap can also come from events the key's scope no
//     longer lets through. After another epoch nothing is acknowledged, and
//     the oldest event is answered.
//   - One request per key at a time: another gets 409 PULL_IN_PROGRESS while
//     one waits. When the client of a waiting request disconnects, the turn
//     is free as soon as the server notices it. If it does not, such as after
//     a lost network, the turn is free at the end of the wait, at most 25 s.
//   - While the revocation of a key is being saved, a new request with it
//     gets 403 FORBIDDEN at once, and so does one that has not looked for
//     events yet. One that waited already waits on without events, and ends
//     with 403 once the revocation is saved. If it cannot be saved, the
//     request is answered as usual, with the events that came meanwhile. If
//     its wait ends before the save does, the answer is 204, with a cursor
//     that does not acknowledge those events; if some of them are dropped,
//     the numbers after it have a gap.
//   - A waiting request ends with 403 FORBIDDEN at the end of its wait at
//     the latest when its key expires, and with 503 SHUTTING_DOWN when
//     Shutdown is called.
//   - wait is one or two digits, 0 to 25. after and wait may appear once
//     each and not be empty; other parameters are ignored. A cursor above the
//     last number given out is 400 BAD_REQUEST.
//   - The HTTP client needs a timeout above wait, and so do the server and
//     the proxies in front of it: see [Relay.APIHandler].
//
// # State file
//
// Keys, and targets registered over HTTP or adopted, are kept in
// [APIOptions.StateFile], replaced atomically and written with mode 0600,
// or only in memory without one. It holds the targets' full URLs: keep it
// as a secret. The format is shared with monobank-rs: either SDK reads the
// file the other wrote. A file that is damaged stops [New], with an error
// that names the field and the entry: every field the relay writes is required (only
// "targets" and a target's "slot" may be left out, when empty), names are
// matched exactly, and a repeated or unknown field, a value of another type
// or text after the object is refused, and so is a key's expiresAt
// below 0. One later than the maximum is read as the maximum.
//
// A URL that the rules now refuse, and an older version took, is no damage:
// its target is held back, as described under "Targets over HTTP".
//
// A change is used once the file has it. [New] makes a
// state file that others may read 0600, and fails when it cannot, for
// example because another user owns the file. It also drops the keys that
// have expired by the system clock: with a clock set far ahead at start,
// valid keys are gone from the file at its next write, and with one set
// behind, an expired key works until the clock catches up. Neither the API
// nor anything it reports carries a credential, a key name, a URL path
// or a client address.
//
// # One process at a time
//
// Two processes with one state file would overwrite each other's keys and
// targets, so [New] locks the file beside it with the same name and ".lock"
// (flock on Unix, LockFileEx on Windows), and reads the state only then. It
// tries for 30 s and then fails with [ErrStateFileInUse]; a wrong option
// fails before the wait. [Relay.Shutdown] gives the lock up after the last
// write, and the system does when the process ends in any other way. The
// lock file is empty and is never deleted; one left behind blocks nothing.
// Two relays of one process follow the same rule.
//
// A deployment that stops the old process only once the new one is ready
// does not work with a state file: the new one waits for the old one, and
// the old one for the new one. Stop the old process first (in Kubernetes,
// the strategy Recreate). If the new one starts while the old one is still
// shutting down, the old one has 30 s for the rest: keep the ctx of
// Shutdown, and what the program does before it, below that. On one machine
// the state file is free before the port is: Shutdown of the relay comes
// before the one of http.Server, which closes the listener. So when
// [net.Listen] of the new process finds the address in use, try it again for
// a while.
//
// The lock file has mode 0600. If it exists and this user may not open it,
// for example because the relay once ran as another user, New fails at once
// with ErrStateFileInUse: that user's process may have the state file. On NFS
// the user has to be allowed to write it.
//
// The directory of the state file has to exist: without it New fails, with
// an error that matches [fs.ErrNotExist], and does not create it. A relay
// that started without a lock there would not keep out a second one once the
// directory is made.
//
// Give every process the same path. A state file reached by two names (a
// symbolic or a hard link) counts as two files for the lock, which is beside
// the name.
//
// Where no lock can be had, New reports it once to [Options.OnError], and the
// relay works without: then see to it yourself that one process has the file.
// That is so if there is no lock file and this user may not create one (no
// permission, or a read-only file system), and if the file system or the system
// has no such locks, as Solaris, AIX and Plan 9 here. After any other error of
// the lock file, such as a full disk, too many open files, or a directory, a
// FIFO or a link to nothing in its place, nobody knows whether another process
// has the state file, so New fails with an error that names the cause. Keep the
// file on a local disk: over a network, a lock may not be seen by other
// machines.
package relay
