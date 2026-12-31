# Architecture

How this SDK is built and why. This is a living document: it describes the code as it is.
When a change makes it wrong, update it in the same branch. Changing a *decision* written
here (public API shape, wire behavior, security, scope) is agreed with the maintainer
first.

## Packages

One package per monobank API, most of them on top of one shared HTTP client. On the right:
what each imports from this module, not counting the value types.

```text
monobank (root)        HTTP client: options, retries, rate limits, errors    auth
auth                   Authorizer interface, personal token, corporate ECDSA  internal

bank                   rates, bank key, models of personal and corporate     monobank, internal
personal               Personal Open API (X-Token)                           monobank, auth, bank, internal
corporate              Corporate Open API (signed requests), monoKEP         monobank, auth, bank, internal
business               corp-api for legal entities (X-Token, own host)       monobank, internal
acquiring              /api/merchant/* (X-Token) and its webhooks            monobank, internal
openbanking            PSD2 (client certificate)                             monobank, internal
installment            Покупка частинами (HMAC-SHA256), own HTTP client      internal
jar                    public jar lookups and top-up links, own HTTP client  internal
webhook                personal webhooks                                     bank, internal
webhook/relay          relay/1 filter and forwarding (with monobank-rs)      webhook, bank, internal
undocumented           Configure and Report for undocumented API behaviour   internal
internal/acquiringopt  carries acquiring's own options in a monobank.Client  -
internal/baseurl       checks the base URL given to a client                -
internal/banktext      escapes and cuts bank text; relay names use its set  -
internal/keycache      webhook key cache: shared, bounded, throttled fetch   -
internal/dedupclaim    asks a deduper for an event; time limit of a          -
                       delivery's store calls before the function
internal/eventjson     lenient reader of the webhook keys the SDK uses       -
internal/h2test        HTTP/2 server for this module's tests                 -
internal/inprogress    counts verified deliveries, for WaitForHandlers       -
internal/keylock       per-key lock that serializes webhook deliveries       -
internal/lenient       values of another JSON type: text of error bodies,
                       optional fields of an answer                         internal
internal/masktest      checks of a masked view, for this module's tests      -
internal/notsent       whether a call was sent, and refused each time        -
internal/repeated      a 4xx on a repeated delete: gone, or unknown         root, internal
internal/redact        masking rules; masked text for fmt and error chains   -
internal/relayseal     seals webhook.Relay; marks a Forward error for 503;
                       checks MaxBodyBytes against a relay                   -
internal/relaycode     the error codes of relay/1, which reports pass over  -
internal/retrywait     marks the refusal of a retry pause past the deadline -
internal/nilctx        the error for a nil context                          -
internal/reqtext       JSON of a request; refuses text that is not UTF-8     -
internal/errcode       which success is an error for what it says     internal
internal/ccy           which number is a currency code, in answers and requests   -
internal/jsonfield     decoding errors that name the field, not its value   internal
internal/transport     HTTP transport of the SDK's own clients, time limits     -
internal/undoc         reports of undocumented API behaviour: names, types   internal
internal/undocopt      gives the root client a package's models, for undoc   internal
internal/useragent     the User-Agent of every request to the bank          -
internal/sameid        compares the id of an answer with the one asked for
internal/webhookurl    checks the address given to SetWebHook, SaveWebhook   -
internal/webhookurltest  addresses for the tests of that check               -

money, currency, mcc   value types, no I/O
monobanktest           fake server and helpers for users' tests              monobank, bank
otelmonobank/          OpenTelemetry tracing, a separate Go module           monobank
laravelmonobank/       Laravel Go package, a separate Go module (Go 1.27)    monobank, its API packages
```

## Corporate key formats

The SEC1 sequence follows RFC 5915. In the PKCS#8 envelope the optional fields
follow RFC 5958 section 2. Attributes [0] appear at most once directly after
the private key and may contain several attributes. A single primitive [1]
may follow, before any extensions. A second [1], including a constructed one,
is refused even if the point matches. A [2] before [1] is out of order.

Unknown constructed extensions wrap one readable element. Its universal tag
need not be known to the SDK. Go's ASN.1 reader bounds tag numbers, excluding
2^31. For compatibility both versions 0 and 1 load with or without the outer
public key. Stored points, including supported hybrid encodings, must match.
A PEM Proc-Type ending in ENCRYPTED indicates encryption. Other values and
DEK-Info alone do not establish that the key is encrypted.

## Requests

Most API clients wrap `monobank.Client`, so base-URL resolution, retries, rate limiting,
hooks, logging and error mapping are written once. What differs between the APIs is how a
request is authorized, and that is an `auth.Authorizer`: an `X-Token` header for personal,
business and acquiring; signature headers for corporate, chosen per call because they
depend on the endpoint. For Open Banking the credential is the client certificate in the
TLS handshake, and the authorizer only adds headers.

`installment` and `jar` do not use it. Each is a small client on `net/http` with its own
options and error type, so `monobank.Option`s (retries, hooks, tracing) do not apply to
them. Both have a retry option of their own, `jar.WithRetry` and `installment.WithRetry`
(see "Retries and rate limits").

Every request to the bank carries the SDK's `User-Agent`,
`go-monobank-sdk/<version> (<os>; <go version>)`, so that monobank support can tell it from other
clients. The value has one source, `internal/useragent`: the shared client sets it in `Client.Do`,
`installment` and `jar` in each request they build. `WithUserAgentPrefix` of the root package,
`installment` and `jar` puts the application's part in front, `<app> <sdk>/<version>`, the form
agreed with monobank-rs. The part is trimmed of spaces and tabs and has to be visible ASCII and
spaces, also agreed with monobank-rs: RFC 9110 makes a product a token and calls other characters
obsolete. Another part is refused (`ErrInvalidUserAgent`, without the value). In `installment` and
`jar` `New` returns that error. `monobank.New` returns none, so there the error is kept and
`Client.Do` returns it first: the call is reported as not sent (see `internal/notsent`).
`monobank.WithUserAgent` replaces the whole value, which monobank-rs does not offer; it ignores a
blank one, and one `net/http` would refuse (a line break, an ASCII control character but a tab) is
kept as an error in the same way. A valid `User-Agent` already on the request given to
`Client.Do` wins. The client checks header names and values before the first attempt and again
after the request hook. A local refusal never marks the transport as reached. The relay reports
a bad user agent or base URL in `AccountCheck.Options` without exposing the value.
`installment` and `jar` take no request from the caller, so there the `Transport` of the
caller's `*http.Client` has the last word. The relay sends its own `monobank-relay/<version>`,
with the version from the same package, to its targets, which are not the bank.
`TestEveryRequestHasUserAgent` reads the source and fails for a request built without a path to
the header.

Clients are configured with functional options. The options of `acquiring` that are not
about HTTP (`WithMode`, `WithSplitOnTestToken`) are `monobank.Option`s too, because that is
what `acquiring.New` takes: they record their value in an unexported field of
`monobank.Client`, which `acquiring` reaches through `internal/acquiringopt`. Test mode
changes nothing on the wire. It is a declaration by the caller, on which the client refuses
a few calls before sending them (`acquiring.ErrTestMode`).

A plain `http://` base URL is refused unless the host is loopback or the caller opts in:
requests carry tokens and signatures, and responses carry balances. Every client also
refuses a base URL without a scheme or a host, or with user info, a query, a fragment or a
port outside 1..65535 (`internal/baseurl`): `jar.New` and `installment.New` return the error,
the others return it from every request. `Client.Do` takes a path on that URL and refuses a
target with a host of its own. An `X-Token` that is blank, has a space at either end or a
character a header cannot carry is refused before the first request. No client follows
redirects, because the APIs do not redirect: a 3xx answer is an error. `http.Client` would fail
on a `Location` that cannot be parsed and lose the answer, so `internal/transport` drops such a
header on the way. A caller's
`*http.Client` is copied with its own `CheckRedirect`, and the caller's value is left as
is; a custom `monobank.HTTPDoer` that is not an `*http.Client` keeps its own policy.

The path of a base URL is a prefix for a reverse proxy that routes by it and removes it.
The request is authorized before the prefix is added, so a corporate signature covers the
path the bank receives. Without the caller's own `*http.Client`, each attempt is bounded
by 60 s and the connection by 10 s, in every package (`internal/transport`, decision of
2026-12-30). A response body with an expected status is read up to 64 MiB
(`WithMaxResponseSize`), an error body up to 64 KiB. Where `Client.Do` decodes JSON, an
empty body is an error, except for 204 and `HEAD`; endpoints that document no body do not
decode. A `business` answer without the `id` of what the call made, or without the state of
the payment or salary registry it asks about, is the same error. So is one without a balance
or an amount, without the currency of an account, without the `id` of the contact or operation
asked for, or without the result, the status or a count of a payslip call, because a zero there
would look like data. After a payslip upload or send, which take no idempotency key, that error
and one of a 200 whose body cannot be read to the end or decoded also match
`business.ErrOutcomeUnknown`. An `installment` answer without the field the call is made for is
`ErrIncompleteResponse`: apart from the payslip answers, the specs mark no field of these as
required, but an empty id, an empty state or a `false` nobody sent would look like a result. A
string of whitespace only counts as missing. The details of an installment order are refused
only when they have no known field at all, because an order not made through the API may lack
`store_order_id`. After `ConfirmOrder`, `RejectOrder` and `ReturnOrder` the text of that error
also says that the bank may have done the work and that the order has to be read before a
repeat. A 200 of `ReturnOrder` with a status other than `OK` and an answer of `OrderState`,
`ConfirmOrder` or `RejectOrder` about another order are that error too. Ids are compared by
`internal/sameid`: two UUIDs without regard to case, any other text exactly.

One rule holds for the rows of every list (#677; `internal/rowerr`, shared with monobank-rs). A row
that cannot be read is left out, and the others are given. A call returns them beside an error that
wraps one `monobank.RowError`, with the index of the row, for each lost one; an iterator yields each
RowError by itself and goes on. `errors.As` finds a RowError only if nothing but such rows is
missing: an error that ends a walk or a page early hides those before it (`rowerr.End`) and
keeps only their text and sentinels (`ErrStatementRowsUnreadable`, `ErrGrantsUnreadable`,
`ErrUnreadableRow`, `ErrIncompleteResponse`). So a caller who stops at any error loses nothing
without knowing, and one who goes on after a RowError knows that the list is not complete. A
row of a list inside a single object is no RowError (`rowerr.Nested`; decision of 2026-12-31):
the refunds of one invoice, the returns of an order and the balances of an account come beside
an error that says so, since by them a merchant decides whether to refund again. The offset,
the size of a page and the search for repeated pages count the lost rows too, by their text: a
page of lost rows that came before is nothing new, so a bank that repeats it does not hold the
walk. A row is lost only for what it is read for, its id or its money, so that a sum nobody
sent is never 0.00. Still an error of the whole call are the accounts, jars and clients of
`ClientInfo`, the signers of a signature, the nested lists of the payslip answers and the ids
of `openbanking.PaymentAuthorisations`.

A `corporate` answer without the id, link or status the call is made for is an error that
wraps `ErrEmptyResponse`; after `Auth`, `Register` and `SignatureCreate` any 200 that cannot
be used says that the request may have been created. `RegistrationStatus` requires `keyId`
only with `Approved`: the spec promises it after the approval. The registration calls
take the public key from the maker when none is given and refuse another one, because the
bank checks the signature with the key from the body; they go without `X-Key-Id`.

A date that decides access never reads as "without end" when it cannot be read. In
`GrantInfo` such an `expiresAt` is a pointer to the zero time with the text beside it, and
the rest of the page is kept; `CheckAuth` and `CheckAuthStatus` judge an answer in the same
way, and a status whose fields could not be read, or that has a `prolongStatus` without a
`validUntil`, is `ErrAccessStatusUnreadable` in both; the latter returns what could be read
with it. Only an empty JSON object, or one with `validUntil` or `prolongStatus`, confirms the
access: a status answer without any described field is an error (decision of 2026-12-31, as in
monobank-rs). A missing `expiresAt` is a pointer to the zero time too, with no text: only null
means "no expiry" (agreed with monobank-rs).

A page of grants is read row by row. A number in a text field is kept as text
and a value of another type is left empty; a row that is
not an object, null included, is left out and reported by `ErrGrantsUnreadable` beside the rest
of the page, and `GrantsIter` reports it after the page and goes on. A `nextCursor` that cannot be
read ends the walk. The lenient decoding of `GrantInfo`,
`MonoIDInfo` and `Signer` is in unexported types: a public `UnmarshalJSON` would be promoted
into a struct that embeds the type and drop the struct's other fields.

`corporate.Grants` reads one page per call. `GrantsIter` reads them all, ends with an error on
a cursor it has already used, and keeps to the documented 10 requests a minute: the client
remembers when its last ten requests for grants were sent, retries and `Grants` included,
and the iterator waits before each attempt, ahead of the signature. The company signs the time
and path. The limit and opaque cursor go in the query, outside the signature. A null or blank
next cursor ends the list. Only a mask of each request ID comes back, so callers retain the
original ID for revocation.

`corporate.MonoID` and `corporate.ClientInfo` send the same signed client-info
request. The caller chooses the response type according to the grant. For `MonoID` a
200 without any monoID field is `ErrNoMonoIDData`, not an empty identity. Only
`MonoIDInfo` holds identity documents and addresses, keeping them out of
`bank.ClientInfo`. Its log and formatted views hide all fields.

`encoding/json` writes a byte that is not UTF-8 as U+FFFD without an error, so a name in
windows-1251 would reach the bank changed, and two references could become equal. Every request
body is therefore encoded by `reqtext.Marshal`, which refuses such text at any depth and names the
field, never the value. Valid text costs a search of the encoded bytes; the walk through the value
starts only when there is a U+FFFD, and lets through one that the caller wrote. The path and the
query are checked in the `do` of `business` and `openbanking` and the `send` of `acquiring`;
`corporate`, `personal` and `jar` check each id, since the error has to match that of the id. A
test calls every method with bad text in every field, and another one looks for an encoder that
is not `reqtext`. Text in a header is not checked: it is sent byte for byte.

## Retries and rate limits

A request that is safe to repeat is retried by default on 429 and every 5xx but 501 and 505, which
say that the server does not support the request (`retry.Temporary`, one rule for the root client,
`installment`, `jar` and `PollInvoice`; decision of 2026-12-31, shared with monobank-rs): 3
attempts in total, a backoff from 500 ms with jitter, at most 30 s per pause (`Default` in
`internal/retry`, the numbers of monobank-rs, agreed on 2026-12-24). `monobank.WithRetry`
changes the numbers, and `WithRetry(1, 0, 0)` turns retries off; there is no separate option
for that. After a failure of the network it is not known whether the server got the request, so
only reads (`GET`, `HEAD`, `OPTIONS`, a `POST` marked read-only) and requests with an
`Idempotency-Key` are retried, with the same numbers (decision of 2026-12-30, as in
monobank-rs); `PUT`, `DELETE` and a write under `WithUnsafeRetries` are not. The deletes that
go through `internal/repeated` are, if no answer began (`internal/lostanswer`; decision of
2026-12-31): the SDK knows what a 404 on their repeat means. An attempt that got no connection
sent nothing, so it is retried whatever the request, one marked `internal/noretry` included: a
call sent once is repeated only when no connection was made. `NotSent` answers the same
question for the caller (decision of 2026-12-30): a mark in the error's chain (`notsent.Call`),
set by the root client, `jar` and `installment` when none of the attempts of a call got a
connection. The outermost mark counts, and a join has none, so an error of a call inside
another, or beside another, never gives a false "not sent". What says so is not the error but
`net/http/httptrace`: during the attempt a connection was asked for, none was got and nothing
was written (`notsent.Connection`). A call that is sent once, and any other write, is repeated
after a failed connection only with the standard transport, because another one may not report
its connections: an `*http.Client` whose `Transport` is nil or an `*http.Transport` itself,
without a `TLSNextProto` of the caller's (`notsent.Reports`, asked for each attempt; decision
of 2026-12-30). A protocol added with `RegisterProtocol` cannot be seen from outside. Such an
attempt, like one answered with 429 or another refusal, does not count as carried out where
`business` and `openbanking` read a 4xx on a repeated `DELETE`. `internal/repeated` has the
rules (decision of 2026-12-30): after an attempt that may have been carried out, which for
these calls is a lost answer or a 5xx, a 404 with an empty body or a JSON object means "already
gone", and any other 4xx leaves the outcome open. `DeleteContactsBatch` takes every such 4xx
for an unknown outcome, and `openbanking` reads the state.

The error of a call that changes something says once that the operation may have been done
(#633, agreed with monobank-rs on 2026-12-31) after a lost answer, a time-out after sending, a
408, a 5xx, a success status that was not expected and an answer that cannot be used. A 4xx,
429 included, is a refusal: it says so only after an earlier attempt of the first kind, and so
does a failure to connect. Never when `NotSent` is true. `progress.withOutcome` of the root client
adds it; the deletes of `internal/repeated` word their 4xx themselves.

`MayHaveBeenDone` tells a program the same (#676, agreed with monobank-rs on 2026-12-31). The
mark is beside `NotSent` in `internal/notsent`, and each text is made together with it: `Openf`
for the words of a package, `OpenSentinel` for the two `ErrOutcomeUnknown`, `Open` embedded in
`openbanking.AcceptedError`, `Call.LeaveOpen` in the root client. The outermost answer of a
call counts, so an error that a read took from another call is not open; unlike `NotSent`, a
join is looked into. The one error with the mark and without the words is that of an answer
into an `io.Writer`, which the caller of `Client.Do` words itself. What a request of the
application's own does is known by its method only, since the mark of a read-only `POST`
(`internal/readpost`) is internal. `laravelmonobank` does not use it: its 502 means that the
bank answered.

A whole success in which `errCode`, `errorCode` or `errorDescription` says something is an
error of every call of every package, read or write, whatever stands beside it (#633 and #663,
agreed with monobank-rs on 2026-12-31). No published spec has one of them in another successful
answer. `Client.Do` returns it as an `APIError` with the status of the answer, `jar` as its own
`APIError`, `installment` as `ErrIncompleteResponse` with the field in the text.
`lenient.ReadFailure` reads the three fields alike: `null`, a blank string, `false`, and a list
or an object of nothing but these say nothing; any other value does, 0 too. The text of the
error has a string or a number as it is, and of a value of another type only the name of the
field. `internal/errcode` has the rule and the marks of a call: each package sends its requests
with `Strict`, and `Data` is for the four answers in which the `errCode` tells why a payment
failed (`InvoiceStatus`, `SyncPayment`, `PaymentDirect` and `WalletPayment` in `acquiring`).
There one `errCode` is an error if the `invoiceId` did not come, whatever else did
(`lenient.CodeWithout`), and a repeated one if nothing is beside it but what describes an
error, which `lenient.Refusal` finds out: `errText`, `message`, a trace id, `null`, a blank
string, and a list or an object with nothing but these in it do not count. The other two fields
are always one (decision of 2026-12-31, as in monobank-rs). A state beside such an `errCode` is
returned with the error. In a caller's own `Client.Do` a field that `v` can show
(`errcode.Shown`) is an error only with nothing beside it too; one that it cannot show always
is, and a decoding error names the first field there is. An error status that the caller
expects is the caller's to read.

A `business`, `corporate` or `personal` write that needs nothing from its answer, deletes included,
takes an empty body or any whole JSON value without one of these fields for done. Anything
else, such as a page of a proxy, is an error that says that the operation may have been done
(decision of 2026-12-31, agreed with monobank-rs). It is read into an `errcode.Unneeded`, by
whose type the client knows an empty body to be enough: an error that only matches
`ErrEmptyResponse` may come from the application's transport. `PayslipPDF` gives only a body
that starts with `%PDF-`.

A write that finds the id of what it made beside such a field returns the result with the error, so
that the id is not lost (`nofield.Beside`; in `acquiring` `readWrite`). Only `acquiring` has the id
in the text too: a `tokenRequestId` or a `requestId` of monoKEP does not go into a log.
`business.PreparePayment`, `CreateSalaryRegistry` and `SubmitSalaryRegistryBatch` do the same
when the answer broke off after the id (`ReadPart`, which the root client calls), and the last
two when a field beside the id does not decode; the timestamps of a registry, and that of the
status, are read leniently and never an error.

An answer that breaks off is a failure of the network too, so the same calls are repeated, but
for the deletes.
For a call that changes something, an unusable answer with an expected status (broken off, over
the limit, not the JSON expected) is an error that says that the operation may have been done.
The root client adds it once, also for a call without a response body; a package that
words it itself passes an `io.Writer`, and then the client adds nothing. A success status that
was not expected (202) is no refusal, so its `APIError` says the same; a method that returns only
an error and expects 200 takes a 204 for done (decision of 2026-12-31). A whole JSON object, list
or string before the break is enough for such a call (`jsonfield.Whole`). A 4xx after an
attempt with an `Idempotency-Key` that may have been carried out says so and asks for the same
key. A `Retry-After` within the cap is slept; a longer one ends the retries, and the error
carries the wait (`APIError.RetryAfter`). A pause that would last until the context's deadline
or longer is not begun either. That error, and the one of a context that ends, a rate limiter
that fails or an attempt that cannot be prepared (the authorizer, the body, a header) before a
retry, wraps both the reason and the last failure. A `Retry-After` date is measured from the
`Date` of the same answer, however far that is from the local clock, so a device whose clock
stands at 1970 waits right too; the local clock counts only without a `Date` that can be read
(agreed with monobank-rs). The text of a failure of the transport is cut like the bank's, after
512 characters (`redact.Cut`). `POST` and `PATCH` are retried only with an `Idempotency-Key`
header or `WithUnsafeRetries`, because a 502 can arrive after the bank has already done the
work, and a second attempt would be a second payment. Three POSTs only read and are retried
like a `GET`: `business.SearchSalaryRegistryRecipients` (bank support, 2026-12-24),
`personal.PaymentStatus` and `corporate.RegistrationStatus`. Their `internal/readpost` mark
belongs to the individual request so another call sharing its context cannot inherit retries.
It never marks a write unsettled. The method alone does not decide it: a package marks the
context of a request for an endpoint that is not safe to repeat (`internal/noretry`), and
`Client.Do` sends a marked request once (it may try again to connect), whatever the retry
policy, `WithUnsafeRetries` or an `Idempotency-Key`. The mark also covers the retry below the
client: `http.Transport` sends a `GET` again by itself when a reused connection breaks before
the first byte of the response, so a body-less marked `GET`, `HEAD`, `OPTIONS` or `DELETE` gets
an empty body it cannot reopen; one with a body only loses `GetBody` (`noretry.DisableReplay`).
The cost is on HTTP/2, which the default client speaks to the real API: there Go repeats only
what the protocol says the server did not process (a refused stream, a `GOAWAY`), and a marked
request now gets an error instead; the repeat that Go 1.26 makes after a `PROTOCOL_ERROR`
reset, which the server may have processed, is closed too. A `RoundTripper` of the caller's
that replaces the body or `GetBody`, or a retry layer of the caller's own (`WithHTTPDoer`), is
outside the mark. The mark is internal, so it adds no public API. Marked are, first, the writes
that move money or create something that can be paid and have no documented `Idempotency-Key`
(decision of 2026-12-30): in `acquiring` `CreateInvoice`, `CancelInvoice`,
`CancelInvoicePartial`, `FinalizeInvoice`, `FinalizeInvoicePartial`, `PaymentDirect`,
`SyncPayment`, `WalletPayment`, both `POSTransactionCancel` methods, `SubscriptionCreate` and
`SubscriptionEdit`; in `openbanking` `CreatePayment` and `StartPaymentAuthorisation`;
`personal.Client.CreatePayment`. Then the calls that take back something payable, where a
repeat after a lost answer could report work that was done as a failure or undo a newer state:
`RemoveInvoice`, `QRResetAmount` and `SubscriptionRemove` in `acquiring`,
`personal.Client.CancelPayment`. The three `business` calls with an `Idempotency-Key` keep
their retries. Also marked are `acquiring.Client.Receipt` with an email, a `GET` with a side
effect (the bank sends a letter), two `DELETE`s, `acquiring.Client.DeleteCard` and
`corporate.Client.SignatureCancel`, and the `corporate` `POST`s that cancel a request, revoke a
grant or file a name change, and `acquiring.Client.MonoPayKeyDelete`, where a repeat after a
lost answer could report work that was done as a failure, and the ones that create something,
`Auth`, `Register` and `SignatureCreate` in `corporate` and
`acquiring.Client.MonoPayKeyImport`, where it could create a second one; `WithUnsafeRetries`
does not turn these back on. So are `openbanking.Client.CreateConsent` and
`StartConsentAuthorisation` (decision of 2026-12-30, parity with monobank-rs): a second consent
may replace the first, and the spec does not say how. The `DELETE`s in `business` and
`openbanking` are retried, and a 4xx on a repeated attempt is read as "already done" per
endpoint (see their godoc).

A write is repeated only by the SDK's own retries, and every attempt is counted. For that it
goes through `noretry.DisableReplay`, at the same
cost; `installment`, whose API has no idempotency key, does this for each request it sends,
reads included: their repeats are counted by its own retries (see below). Where that would
change the request on the wire it goes through `noretry.Guard`, which leaves the
request on the wire as it is and stops a second HTTP/2 attempt through
`net/http/httptrace`. On HTTP/1.1 the guard does nothing, so an idempotency key that a
caller's `RoundTripper` adds makes a body-less `POST` repeatable there. The
clients of `webhook/relay` and `jar` are outside this rule. In `jar` the one `POST`,
`ByShortID`, is treated as a read, so it is a safe request and is repeated on purpose (see
below).

`installment` uses the same loop, `internal/retry`, with the same numbers and the same rules
for the pause and the deadline (decision of 2026-12-30). All its requests are `POST`, so the
method says nothing; the calls that only read are repeated (state, data, info, paid check,
client validation, report, guarantee letters), and those that create or change something carry
the `internal/noretry` mark and are sent once, also when they could not connect. It retries
after the same statuses (429 and every 5xx but 501 and 505) and after a transport failure:
repeating a read is safe even if the bank did get the first one. An answer with the expected
status whose body cannot be used is not asked for again. Each attempt has the timeout of the
caller's HTTP client. `installment.WithRetry` has the arguments of `monobank.WithRetry`.

`jar` retries both of its lookups, `ByLongID` (a `GET`) and `ByShortID` (a `POST`), by
default, on the same statuses and a failure of the network, through `internal/retry` with the
numbers and rules above. `jar.WithRetry` has the meaning and arguments of `monobank.WithRetry`.
`jar.APIError` has no `RetryAfter`, so the wait is not in the error. Of the answers the retry
goes by the HTTP status only: a 200 with `errCode` `TMR` is returned as it is, as is a 404.
Only a 200 needs its body whole: for another status a body that breaks off does not hide the
status, so a 503 with one is still retried, as in the root client. `ByShortID` is a `POST` with
no idempotency key. The bank does not document that endpoint, and as far as the SDK has seen it
only looks a jar up, so the SDK treats it as a read and the rule that only keyed `POST`s retry
does not apply to it: it goes through the same loop, with the request and its body reader built
anew for each attempt, and it may be sent more than once. `PayLink` sends nothing. What a
caller gets after the last attempt has the shape it had without retries: the `*APIError`, with
`ErrRateLimited` wrapped around it for a 429.

The jar endpoints are in no published spec, so an answer is checked only for what a jar
cannot do without: `ByLongID` returns an error for one without `jarId`, `amount` or
`currency`, `ByShortID` for one with none of its jar fields or with a blank id and no other, and a
missing `jarAmount` shows in `SendInfo.HasJarAmount`. The error of a 200 that was read to its
end wraps an `*APIError` with that status; that of one that broke off is the error of the read.

Client-side throttling is opt-in (`monobank.WithRateLimiter`) and applies to every
attempt, retries included. A token that cannot be one is refused before the wait, so it takes no
slot. Each attempt is authorized after its limiter wait, so a
corporate signature and its `X-Time` are never older than that attempt; `corporate`
passes its per-call signer to the shared client for this. A `KeyedLimiter` bucket is
evicted only when it is full again and has no waiter, so eviction does not reset a limit.
A `Limiter` serves waiting calls in the order they came: they stand in a queue, and only
the first one watches the clock. A cancelled wait leaves the queue and those behind it move
up. A wait that would last until the context's deadline or longer is refused at once, with
the marked error of `internal/retrywait`, so that polling and the relay can tell it from a
request that timed out. The time is an argument of the code that decides, which the tests use.

The personal client supplies one default limiter key for all statement calls
and one per payment route. Explicit caller keys take precedence. Client info
and webhook calls still share the empty default key. The account calls of `openbanking`
(accounts, balances, transactions) use the consent id, because `frequencyPerDay` is a field of
the consent.

Personal payments are three POST requests through the shared client. `CreatePayment`
marks its request with `internal/noretry`, so it is sent once whatever the retry options:
neither the client nor `net/http` repeats it. After an error that leaves the outcome
unknown the caller repeats the call with the same `externalId`, which the bank refuses for
24 hours. The receiver and the purpose are checked before the request, only by what the
spec states (one kind of receiver, its format, 3 to 420 characters). The optional `account` is
an opaque debit account ID. The bank checks account eligibility, ownership and the stricter
purpose rule for `fop` payments. The client makes no extra lookup. In the answer to a create
any field that does not fit is left at its zero value, so it cannot cost the caller the
`paymentId`; without a `paymentId` the error says that the outcome is unknown. A status needs
`paymentId` and `status`. A cancel is sent once, and any error after its 200 says that the
payment may be cancelled. What could be read of an incomplete answer comes beside the error.
Status and cancellation use the same model, with the response currency applied to the total and
to each card debit. The bank sends the final status to `callbackUrl`, or to the token's
statement webhook when none is given; that body is a payment status, not a `StatementItem`, and
has no documented signature, so the status call is what confirms it.

Statements have no cursor. The range helpers of `personal` and `corporate` share
`internal/statement`: it splits a range, in whole seconds, into windows of at most 31 days
and never sends a request with `from` equal to `to`, which the bank answers with 400. It
walks the windows from `to` backwards, so the whole range comes newest first, the same
order as in monobank-rs, and a caller can go on after a failure from the last row it got.
Both the range helpers and `bank.DrainWindow` return `bank.ErrInvalidTimeRange` without
a request when `to` precedes `from` and when `from` is not later than 1970-01-01 UTC, which is
a time that was not set. A later HTTP 400 remains an error alongside the rows
already delivered. The SDK cannot infer the end of history from a range error. A `to` more than an
hour past the client's clock is cut to that hour, because the walk starts there and the
bank refuses a window that starts in the future. Each
window is drained by `bank.DrainWindow`: the bank keeps the newest 500 rows of a window, in
an order the corporate spec says not to rely on, so a full page moves `to` to its oldest
row by `time`. That one second comes again on the next page, and the drain skips one
row for each it has given: an equal one, else one with the same id and amount (a hold may
have settled), else one with the same id and an amount of the same sign (it may have settled
at another amount; 0 goes with either sign), unless more such rows are left than were given. A
payment and its reversal under one id are two rows in any order; rows without an id are
compared whole, so a hold without one can come twice. When a full page lies within one second,
the rest of that second cannot be fetched, and the drain stops with `bank.ErrStatementOverflow`
rather than lose rows without saying so. A row without a time (`time` missing or `null`, read
as the zero time) cannot be placed in the window, so it stops the drain with an error too. The
statement calls themselves refuse a `null` answer and leave out a row without `id`, `time` or
`amount`, or with one of these, another amount or a currency code that cannot be read
(`internal/statement.Page`, `bank.ErrStatementRowsUnreadable`); `bank.Transaction` does not,
because webhooks decode it as well. For the walk a stand-in keeps the place of a lost row, so a
full page still counts 500, and `Range` gives its error there. A row without a readable time
has its place at the end of the window, before the other rows of its page; a full page in which
no row has a time ends the walk with an error. An open-ended `to` is fixed when a call, or each
range over an iterator, starts. The `personal` helpers also wait between their own requests,
because the bank allows one statement call a minute.

`business.StatementAll` pages the corp-api statement, which has no offset either, from the
oldest operation to the newest. Each page continues from the second of the last row, and
the rows of that second already given are skipped by a count of each, as a whole. A hold can close
between two pages, with another amount too, so what is left of them is then matched by the fields
that stay (id, time, reverse flag, receipt, external reference, counterparty), only if the page has
the whole second, exactly as many such rows, and no more rows with that id, time and flag than were
given: a hold can get a receipt as it closes, and then a new row would pass for it. When that
is not so, a row comes twice rather than not at all (decision of 2026-12-31). The spec does not
say whether the bounds it is sent are included, so the walk asks for a second more on each side
(not for one in the future when `to` is zero, unless one second is left) and drops what is
there; when a page shows that the lower bound is included, that one is sent exactly. A page
that is not oldest first, or a row outside the period, ends the walk with
`business.ErrStatementOrder`: the documented order of the iterator is oldest first, so it does
not page a bank that answers the other way round. A largest page within one second does not
show the order, so before it is reported as an overflow the walk checks once that nothing older
was hidden. A row that cannot be read keeps its place if its time can be read: a stand-in with
that time moves the walk, as in `internal/statement`, and its `monobank.RowError` comes there.
One without a time, or with one that does not fit between its neighbours, gives its error
before the operations of its page. When such rows fill a full page, alone or with rows of one
second, nothing tells whether that second is too full or what they hid, so the walk ends with
an error that says so, after theirs.

`business.ContactsAll` and `SearchContactsAll` page by offset. A page may equal the one before
it (the list moved, or contacts without an id are alike), so the walk goes on; the same page
three times in a row is `monobank.ErrEmptyResponse`, and so are ten pages in a row without a new
contact while more are promised, as in `acquiring`, and an empty page with `hasMore` true. A contact
without an id is always given, but counts as new only if an equal one was not given before: two such
pages that take turns would otherwise never end the walk. An answer without `contacts`, or a
recipient search without `recipients`, is the same error and not an empty list.

`acquiring.SubscriptionListAll` and `SubscriptionPaymentsAll` page by number, up to
`totalPages`; monobank-rs has the same rules for repeated pages and rows. Another `currentPage`
than the one asked for is `monobank.ErrEmptyResponse` (the first one given settles whether the
bank counts from 0), unless it is the last page in answer to one past the end: that ends the
walk, as a page without rows and with a `totalPages` below the page asked for does. Rows with such
a `totalPages` and the `currentPage` asked for contradict each other, and that is the same error,
also in the first answer of a walk. Without a `currentPage` such a `totalPages` is that error
only if a row is new (#677): neither given before nor, for a charge without a readable date or
a lost row, one of the page before, which a bank may give once more. The same error ends it
when more pages are promised but, in answers without `currentPage`, the same page came three
times in a row, or ten pages in a row had no new row. A row that an earlier page has given is
not given again: a subscription by its id, a charge, which has none, by the moment of
`chargedAt` with the status, the amount and the currency. A charge without a readable date is
never taken for another one.

## Data and errors

- Amounts are integer minor units. `money.Money` pairs them with an ISO 4217 code.
  `installment` has its own `Money`, because its API sends hryvnias as a JSON decimal;
  where corp-api sends a decimal balance, an accessor converts it to `money.Money`.
  The bank's signature of an `installment` guarantee letter covers the values as they came, so
  its types keep the text of every value, a number included, and an amount that is not exact
  costs its `Money`, not the letter (`installment/decode.go`).
  A field gets a currency code only when the response names it. A statement row
  (`bank.Transaction`, shared by personal, corporate and the personal webhook) names
  only the operation's currency (`currencyCode`; checked live 2026-12-16, the spec
  says account currency), and `OperationAmount` always gets it. `Amount` and
  `Balance` are in the account currency, which none of these paths has without another
  call. When `amount == operationAmount` and is not 0, the operation was in the
  account's currency, and `Amount`, `Balance`, cashback and commission get
  `currencyCode` too. Otherwise they stay at code 0, so `Rates.Convert` returns
  `ErrNoRate` instead of a wrong number; 0 is excluded because a 0 USD card check would
  tag a UAH balance as USD. The limit: a foreign row whose two amounts coincide is
  tagged with the operation's currency. `SetAccountCurrency` sets `Amount`, `Balance`
  and commission from the account in either case, and cashback only if decoding
  tagged it.
- A currency code is 1 to 999 (decision of 2026-12-31, shared with monobank-rs).
  `currency.Parse` has the rule, and `internal/ccy` applies it to the numbers in answers and
  requests. A code in the range that the SDK does not know is read. In an answer 0 is no
  currency, as if none had come. What another number is depends on the field (#707); a value of
  another JSON type follows the rules of its field.

  | The code is of | 0 or missing | below 0 or above 999 |
  |---|---|---|
  | an account or jar of `ClientInfo` (`personal`, `corporate`, managed clients) | 0 | 0, reported |
  | `personal.PaymentStatus`, `CancelPayment` | 0 | 0, reported |
  | `jar.ByShortID`, which sends it as text | 0 | 0, reported |
  | `acquiring.QRDetails`, an entry of `CancelList` in the state of an invoice | 0 | 0, reported |
  | `PaymentDirect`, `WalletPayment`, `SyncPayment`, `T2PPaymentStatus` | 0 | 0, reported
  (`T2PPaymentStatus.Currency` keeps the text) |
  | a row of the `business` statement | 0 in `Amount` | 0 in `Amount`; `CurrencyCode` keeps the
  text, so nothing is reported |
  | a row of the statement of `personal` and `corporate`, a rate | 0 | the row is left out,
  reported |
  | a row of the lists of `acquiring`, `business.Accounts` | the row is left out | the row is
  left out, reported |
  | `InvoiceStatus`, `SubscriptionStatus`, `jar.ByLongID`, `business.Account` | an error | an
  error, reported |
  | a webhook event | `OnUnparsed`, but 0 in `CancelList` | `OnUnparsed` |

  `SyncPayment` reads the refunds one by one, as `InvoiceStatus` does: one that cannot be used
  is an error beside the result, which has the others, because a merchant counts them before
  the next refund (decision of 2026-12-31, as in monobank-rs). It goes beside another error of
  the answer too.

  The calls read the optional ones so (`lenient.Into`, `withoutOddCurrency` in `acquiring`); the
  `UnmarshalJSON` of the models refuses them, because webhooks decode with it.
  `undocopt.Answer.Currencies` puts into the report what a call read as 0 without
  `lenient.Into`. The filter of the relay follows its own protocol, 0 to 999.
- `Rates.Convert` goes through the hryvnia when the table has no row for the pair. That is
  an estimate, not a rate of the bank, as its godoc says; it is rounded once.
- A 200 without what the call was made for is an error wrapping
  `monobank.ErrEmptyResponse` (`internal/nofield`): client info without `clientId`
  (personal only, the corporate API leaves it out under some permissions), a payment status
  without id or status, `null` rates or statement, a bank key without id.
- Values the bank may extend (statuses, types) are string types, so a new value from the
  bank is not a decoding error.
- A field of an Open Banking statement row that is not of the spec's form does not cost the
  caller the rest of the page: a date that does not parse is left empty, a number in place of a
  text is kept as written, a purpose that is a text becomes a list of one, anything else is left
  empty. The account of the page is read the same way. A list that is not a list and a row that
  is not an object, null included, are errors, as they would lose rows. Private types do this
  (`openbanking/statement_wire.go`), so the same `Amount` in a balance or a payment stays
  strict, and so does `openbanking.Date`, the end of a consent. A decoding error names the
  field, not its value.
- In the answers of `bank`, `personal` and `corporate` an optional field of another JSON type reads
  as absent and does not cost the rest (`lenient.Into`): the call decodes strictly first, and only
  when that fails looks for the members that do not fit. What the call needs is named there and
  stays strict: ids, and the lists of accounts, jars, managed clients and signers with their TIN and
  EDRPOU. It is the call that is lenient, not the models, so a webhook still refuses such an event.
  An answer about another id than was asked for (`SignatureStatus`, `PaymentStatus`,
  `CancelPayment`, `RevokeGrant`) is an error without a result. `Rename` and `RenameCancel`
  check the state the spec promises (decision of 2026-12-31, as in monobank-rs), and return the
  result beside the error. `Rename` needs a `renameRequest` with a status and the name asked
  for, spaces aside, or the change may have been requested; the name is compared first, because
  a refusal of an older request says nothing of this one. One that is declined, not signed,
  canceled, expired or failed is an error with that status, and an unknown status is none.
  `RenameCancel` needs `canceled`. The letter case does not matter. `IsSigned` is false while a
  listed signer lacks `tin` or `signature`.
- A field that the SDK reads and that comes twice in one object, in any letter case as
  `encoding/json` reads it, is an error in every answer of a package (`lenient.Repeated`):
  which value the bank means is not known. The three error fields count at the top of every
  answer, and in a row only if its model has them. An id that `acquiring` compares with the one
  asked for counts too, also when the result has no field for it. If a value of a repeated
  error field at the top is filled, the answer is the bank's refusal, an `APIError` with the
  last filled one, and the empty ones do not matter; if all are empty, it is the error of the
  repeated field. The last filled value may be neither a text nor a number: then the refusal
  has no code (as in monobank-rs). Where the errCode is data (`InvoiceStatus`, `PollInvoice`,
  `SyncPayment`, `PaymentDirect`, `WalletPayment`), it is always the error of the repeated
  field, except in an answer with nothing but a repeated filled errCode and what describes an
  error, which is a refusal there too. In a row of a list it costs that row. Equal keys inside
  `metadata` are no error, as they are the merchant's own data (decision of 2026-12-31). A type
  with its own decoder names what it reads by `ReadsAs` or `ChecksRepeats`, or is reviewed in
  `decoders_test.go`. After a write the error says that it may have been done, and the result
  with the id comes beside it if the id came once. A repeated key that the SDK does not read is
  no error, and no report is made of either. One cheap pass over the bytes tells whether an
  answer can have such a key at all, so nearly every answer is decoded as before. `Client.Do`
  with a type of the application does not look for them.
- One byte order mark before the JSON of an answer or of an error body is skipped
  (`jsonfield.WithoutMark`; RFC 8259, section 8.1), not a second one and not one inside. It is taken
  away once, where a body enters the JSON readers, so the bytes that a caller gets (`APIError.Body`,
  `openbanking.AcceptedError.Body`, a file, `*[]byte` of `Client.Do`) are as they came. The
  body of a webhook keeps it, as the signature covers the bytes, and is then not JSON (decision
  of 2026-12-31, as in monobank-rs).
- `openbanking` reports a field the spec requires that is missing, null or blank
  (`monobank.ErrEmptyResponse`), as `business` does: the ids and statuses, `accounts`,
  `balances`, `account`, and all six of a consent. The spec has no such list for the 201 of a
  consent; there only the id is required. `_links` is not checked, since the SDK builds its
  paths itself, nor are the entries of a list. After a 201 the error is an
  `openbanking.AcceptedError`, returned together with what could be read, because the object may
  exist and the call must not be repeated; as a `net.Error` it is not a timeout, whatever its
  cause. `_links.next` whose address has no readable `pageId` is `ErrUnreadablePageLink`,
  returned with the page: the spec sends that link only when there is a next page. A link
  without an address is no next page. (Decision of 2026-12-30, the same in monobank-rs.)
- `openbanking.Client.TransactionsAll` follows the `pageId` cursors, gives the rows of a page
  before any error about its link, and ends with `ErrRepeatedPage` at a cursor it has followed,
  as nothing else would end it. It and `NewSandbox` are not in the `API` interface, so
  implementations of it keep compiling.
- `ASPSP-SCA-Approach` and `Location` are fields of the results where the spec lists them, outside
  the JSON. They reach the call through its context (`internal/answerheader`), not a hook of the
  client, so concurrent calls do not mix. The root client takes this and the
  other values for one call (`basecheck`, `errmessage`, `limitkey`) out of the context before any
  hook runs, so they do not apply to a request that a hook makes with it.
- Each attempt of `Client.Do` has a request of its own, a clone of the call's: what a request hook
  changed, a context with a time limit too, is not in the next attempt, and the caller's request
  stays as it was. Only the headers of the `auth.Authorizer` stay for the call, because an
  authorizer may set an id once (`openbanking.RequestIDAuth`). (Decision of 2026-12-31.)
- The test-certificate desk has its own server in the spec, so `RequestTestCertificate` refuses the
  production host (`internal/basecheck`). A 201 without a body is a success, as the spec requires
  no field there. `TestCertificateStatus` is a `POST` that only reads and is retried like a read
  (`internal/readpost`). Only a certificate request is accepted as a CSR: one PEM block that
  parses, or its base64, and in `RequestTestCertificate` with an ECDSA key. The block alone is
  sent, as base64.
- `acquiring` checks a 200 answer in the call, not in an `UnmarshalJSON` (`answers.go`): the
  webhook handler and callers decode the same types, and a method on one is promoted into
  the structs that embed it. A write needs its id and status (or the page's URL), a row of
  money its id, status, amount and currency, as far as the spec requires them there; any
  other field may be absent or unreadable and stays empty. A missing field matches
  `monobank.ErrEmptyResponse`. So does an answer about another object than the one asked for,
  wherever it has the id (`askedFor`; decision of 2026-12-31, shared with monobank-rs; ids of
  the bank exactly, `externalPaymentId`, which the application makes, by `internal/sameid`),
  and one without its list, except for the list of terminals, which the spec lets be absent,
  and one beside a `totalItems` of 0. The error of a write says that the operation may have
  been done and comes with what was read; so does that of a body that broke off, unless a whole
  JSON value came before that. An `errCode`, an `errorCode` or an `errorDescription` is an
  `APIError` from the root client, but for the `errCode` of the four answers that have it as
  data. A write without a body in the spec needs nothing: an empty body or any whole JSON value
  without one of these is a success, and anything else (an HTML page, a body that broke off,
  which could have held one) is an error that says the same (decision of 2026-12-31, shared
  with monobank-rs). A bad row of any list, or of the refund history in `InvoiceStatus`, is
  left out, and the others are returned next to an error, so that the answer is not taken for a
  complete one. `ReconcileStatement` cannot see such rows, so a statement with an error must
  not go to it. `PollInvoice` waits out a 408, a 429, a 5xx but 501 and 505, and a request
  without a whole answer until its deadline; any other error ends it, and so do a certificate
  that does not verify, a side that does not speak TLS and one without a common TLS version
  (`crypto/tls` has no type for the last, so it is told by the text). When the context ends it,
  the error also wraps the failure of the last finished poll, if that one failed (decision of
  2026-12-31).
- An unexpected HTTP status is a `*monobank.APIError`, matched with `errors.Is` against
  sentinels such as `monobank.ErrNotFound` or read with `errors.As`. Its `ErrorCode` is the
  body's `errorCode` (corp-api) or, when that is blank or gives no code, `errCode` (acquiring,
  a relay), cut to 512 characters as in monobank-rs; the sentinels go by the status alone, so a
  code `TMR` at a status other than 429 is not `monobank.ErrTooManyRequests`; Its
  `ErrorDescription` is the first of `errorDescription`, `errText` and `message` that is not
  blank (a number in the first is a text too). `Error()` shows the status, the method, the
  route template, the code and the description, and neither the body nor the values of the
  path; `fmt` with every verb, `slog` and `encoding/json` keep to the same (decision of
  2026-12-30). `IsEdgeBlock` and `IsVPNBlocked` go by rules shared with monobank-rs, which the
  bank does not document. An answer with an expected status has to be one JSON value and not
  `null`; an error about it names the method, the route, the status and the field. What the
  bank sent is escaped in the text of the error (`internal/banktext`, the set and the form
  agreed with monobank-rs), so that the text stays on one line and readable in logs; a code and
  a description are cut there to 512 characters. The fields are not escaped or cut to this
  limit. `acquiring.APIError` and `jar.APIError` do the same with their code and text, and
  `installment.APIError` with its message and trace id, each cut in the text to 512 characters.
  `acquiring.AsAPIError` adds acquiring's `errCode` / `errText`; `installment` and `jar` have
  their own `APIError` types, printed alike by `fmt`, `slog` and `encoding/json` as the root
  one is. The codes of `acquiring` and `jar` are read the same way (a number keeps the text it
  was written with) and have the same limit of 512 characters. In both a rate limit
  (`acquiring.IsTooManyRequests`, `jar.ErrRateLimited`) is any 429 or `TMR` at any status:
  `TMR` is documented only under 429, but the jar endpoints send it with a 200 too.
  `openbanking.Messages` returns the entries of the body's `apiClientMessages` or, when none of
  them is an object, of `tppMessages`, the name the Berlin Group standard gives the list; the
  spec states only the first. The first of them fills `ErrorCode` and `ErrorDescription`, and
  `Error()` shows these two; when there is none it says so. The root client learns the form
  from the context of the call (`internal/errmessage`).
- A request that is refused before it is built returns a sentinel of the package that
  `errors.Is` matches, with a text that says what is wrong and names the argument or field,
  never the value. A statement call with an empty account id is `personal.ErrEmptyID` or
  `corporate.ErrEmptyID`, and the text ends with `: accountID`; the range helpers refuse it
  before they look at the range. An empty or blank id in a query or a body is refused before
  the request too; it is trimmed only to decide, never in what is sent: `ErrEmptyID` in
  `acquiring`, `personal` and `corporate`, `ErrInvalidRequest` in `business`
  (`ErrOperationRefRequired` for `Operation`). Every `corporate` call with a request ID
  also refuses one with spaces at its ends or control characters. `corporate.Transactions`
  refuses a period in reverse order or over 2 682 000 s (`bank.ErrInvalidTimeRange`),
  `SignatureCreate` what the schema does not allow and an empty hash type
  (`ErrInvalidSignatureRequest`), `Auth` permissions that are not letters and `sendIds` that are
  not `jar/…` (`ErrInvalidPermissions`, `ErrInvalidSendID`), `Rename` a name that is blank or
  over 200 characters (`ErrInvalidCompanyName`). `X-Callback` and the monoKEP `callbackUrl`
  are checked like a webhook address and must be ASCII. `AllowInsecureCallback`, for tests and
  debugging, lets http through for both; monobank-rs has no such switch. `business.PreparePayment`
  blank receiver code and name, payer id, destination and reference, a currency other
  than `980` and an idempotency key with whitespace at its ends or control characters (the
  spec leaves the rest of the key to the client). The salary registry calls of `business`
  refuse a missing required field. `SubmitSalaryRegistryBatch` and the recipient search refuse
  a person with both a tax number and a document, or with neither: by the spec the batch
  stores a row with both with an error and does not pay it, and the search answers 400, as it
  does without a registry. The spec has no such rule for `CreateSalaryRegistry` and
  `CreateContact`, so there only a blank value or half a document is refused. One bad row
  stops the whole registry or batch before it is sent. Every IBAN of a `business` request,
  those in a path too, has the form of one (29 characters for `UA`; the check digits are the
  bank's to verify), and an `inn` is 10 digits, as the spec says for the recipient search. The
  spec gives the receiver's code and name no form, so only the two swapped are refused: a name
  of nothing but 8 to 10 digits, or a code without a digit that is not all Latin letters, as a
  passport number may be. Control characters are refused in names, codes and references; the
  purpose of a payment and the attributes of a payslip may have line breaks and tabs.
  `additionalInfo` follows its pattern `.{6,130}`, which takes a tab. Values that only look
  something up, delete payslips or finalize a registry are not checked for control characters:
  they may name what was made before the check (#678, as in monobank-rs but for
  `additionalInfo`, the attributes and the lookups). `business.StatementAll` with `to` before
  `from` yields one error matching `bank.ErrInvalidTimeRange` and
  `business.ErrInvalidTimeRange`. `corporate.UpdateCompany` with no field set, or with an empty
  or blank `Permissions`, is `corporate.ErrInvalidCompanyUpdate`, after `ErrNilRequest` and the
  two logo errors; an empty `Logo` is omitted from the body, so it does not count as a field.
  `Permissions` is the full desired set and by the spec removed permissions stop at once, so an
  empty value would remove every permission; the SDK refuses it so that this cannot happen by
  accident. The spec gives the update's email and phone no format, so they are left to the
  bank. It does give the logo's type, size and proportions (PNG or JPEG, up to 200 KB in
  `Register` and 100 KB in `UpdateCompany`, square within 5 px). Both calls check the size
  (`corporate.ErrLogoTooLarge`) and then the type by the first bytes, which are the same in
  every PNG and every JPEG (`corporate.ErrLogoWrongType`, with a text that holds nothing of the
  logo). `Register` refuses an empty logo with the same error, as the field is required; the
  proportions are left to the bank. A QR cart of `installment` is checked against what its
  schema states: `store_order_id` is a UUID in the hyphenated form, in either case and not nil
  (`ErrInvalidStoreOrderID`), and `qr_id` and `result_callback` are not blank (`ErrEmptyQRID`,
  `ErrEmptyResultCallback`). The limits of `products` are the same in the schema of an order,
  so `CreateOrder` shares them: at least one product (`ErrEmptyProducts`), a name of 1 to 500
  characters that is not blank (`ErrInvalidProductName`), the minimums of `count` and `sum`
  (`ErrBelowMinimum`) and the int32 of `count` (`ErrInvalidProductCount`). An order is checked
  against its schemas too: `store_order_id` is free-form with 1 to 64 characters
  (`ErrInvalidStoreOrderID`), `client_phone` is `+` and 1 to 15 digits, `total_sum` is at least
  1 UAH, the invoice has a number, a real `YYYY-MM-DD` date, one of the two sources and a
  `point_id` of at most 50 characters (`ErrInvalidInvoice`), `available_programs` has one item
  with parts from 3 to 25 (`ErrInvalidPrograms`), and `edrpou_code` has only digits
  (`ErrInvalidEDRPOUCode`). Some rules are the SDK's own, for values that cannot be right, and
  the godoc says so: refusing the nil UUID of a QR cart; text of whitespace only in the fields
  of a QR cart, a product name, and the `store_order_id`, invoice number and `point_id` of an
  order; a phone of more than 15 digits (ITU-T E.164), in the client checks too; a
  `seller_phone` that is not of the form of `client_phone` (`ErrInvalidPhone`); a negative
  `nds` or `ext_initial_sum` of an order (`ErrBelowMinimum`). `ReturnOrder` follows the same
  rules: `order_id` and `store_return_id`, both required, are not empty or whitespace only
  (`ErrEmptyOrderID`, `ErrEmptyStoreReturnID`), `sum` is at least 1 UAH and `nds` is not
  negative (`ErrBelowMinimum`), in this order, the one of monobank-rs. The calls that take only
  an order id refuse a blank one with `ErrEmptyOrderID` too, and so do the three guarantee
  letter calls, which then refuse an invoice number of whitespace only (`ErrInvalidInvoice`, an
  empty one is not set and is left out). The SDK leaves whether the id is a the id is a UUID to
  the bank. A supplied invoice date must be a real YYYY-MM-DD date after the number check
  (`ErrInvalidInvoice`). `DailyReport` refuses a blank date (`ErrEmptyDate`) and one that is
  not a real `YYYY-MM-DD` date (`ErrInvalidDate`). The other fields without a stated limit
  (`store_name`, `iban_account`) are left to the bank. A `result_callback` has the form that
  `internal/webhookurl` asks of a webhook address (`ErrInvalidResultCallback`);
  `WithInsecureResultCallback` lets http through and lifts no other rule. The checks run in a
  fixed order, which the godoc states, and the first fault gives the error. `acquiring` does
  the same with the limits its spec states, after its older checks (payment type, amount,
  `ErrTestMode`): `CreateInvoice`, `PaymentDirect` and `WalletPayment` refuse a `Destination`
  or `Comment` over 280 code points, more than 10 `Metadata` entries, and a discount `Value`
  that is under 0.01, has more than two decimals or, for `VALUE`, is not whole; a verification
  invoice has to save the card, and a payment-direct by the client needs a `RedirectURL`.
  `Value` is a `float64`, so its decimals are counted in the shortest text that reads back as
  the same number, which is what `encoding/json` sends. The other rules share
  `ErrInvalidRequest`: one source of payment in `WalletPayment` and `SyncPayment`, their
  required fields, the form of a card's number (12 to 19 digits), expiry (`mmyy`), CVV (3 or 4
  digits) and ECI (1 to 3 digits, may be empty), the form of a subscription's interval, its
  only action, the page of a list, a blank monopay key or email, the two languages of a POS
  refund. An initiation kind the SDK does not know goes out. `FinalizeInvoice` needs an amount
  (`ErrInvalidAmount`), as the spec requires it (decision of 2026-12-30). Rules the bank may
  relax (hold only in UAH, debit only on a QR desk, no `withAppUrl` for either a QR desk or a
  verification) are in the godoc and not checked. The errors of these checks never hold a
  value, and neither do the older ones of `acquiring`: `ErrInvalidAmount` names the request
  field (`CancelRequest.Amount`) and the rule, `ErrInvalidPaymentType` the field and the two
  types it takes, `ErrInvalidPeriod` says that `from` is before 1970 or after `to`, and a
  basket error names the field that is wrong and, from `Basket.Add` and `AddItem`, the position
  of the line, counted from 0 as in `BasketOrder[i]`; `BasketItem.Validate` on its own gives no
  position. What they leave out is the name of the line, its numbers, the amounts and the
  dates. The errors of webhook verification and polling are not refusals of a request and keep
  what the bank sent: the `modifiedDate` of `ErrWebhookNoTimestamp` and `ErrWebhookStale` with
  the age, and the last status of `ErrPollTimeout`.
- `openbanking` checks what the spec states about a request before sending, plus a few rules of
  its own for values that cannot make a useful request, and returns
  `openbanking.ErrInvalidRequest`. In a payment: the amount pattern as written, with no
  trimming of zeros, and an amount above zero, as the pattern is shared with balances; the
  creditor's name (1 to 140 characters), id type and the id's form for that type; at most one
  purpose of at most 420 characters. In a consent: `rights` that are set and listed,
  `consentType` and `validTo`. In both: `[A-Z]{3}` for a currency and the IBAN pattern for an
  account, an account's when set. In headers and the address: a UUID in `X-Request-ID`
  (checked in `RequestIDAuth.SetAuth`, so whatever made it), an IBAN in `PSU-ID` and
  `PSU-Corporate-ID`, since `IBAN` is the only type the spec has for them, an IPv4
  `PSU-IP-Address`, with an IPv4-mapped IPv6 one sent as IPv4, and the enums of the PSU id
  types, the SCA preference, `paymentProduct` and `bookingStatus`. The fields of a
  test-certificate application are set and within their lengths. The patterns are read as the
  whole value, lengths are in characters, and an enum is closed only for what is sent: an
  unknown value in an answer still decodes. The SDK's own rules, called so in the godoc: a text
  of a payment or an application is not whitespace only, `creditorAccount` has an IBAN,
  `rights` have an element (nil and `[]` get the same error) and `frequencyPerDay` is at
  least 1. What else the spec does not limit goes to the bank: a `debtorAccount` or an account
  of a consent without an IBAN, a consent without accounts. The Consent-ID header cannot be blank
  (`ErrMissingConsentID`). An id in a path and the CSR of `TestCertificateStatus` are refused when
  blank, like empty ones (`openbanking.ErrEmptyID`). The checks run in the order of the body's
  fields, then the redirect address and the PSU. A PSU id without its type goes out with `IBAN`, the
  only value of that enum; a type without its id is refused. An id set with
  `ContextWithRequestID` goes with one request: the status read inside `RevokeConsent` and
  `CancelPayment` has its own.
- `TPP-Redirect-URI` is an absolute URI by RFC 3986. The header carries the text as given, so
  the rules look at the text and not at what `url.Parse` makes of it, in the order of the
  Rust SDK, and the error names the first one broken: ASCII; no whitespace or control
  characters; none of `"` `<` `>` `^` `` ` `` `{` `|` `}`; brackets only around the address of
  the host; no backslash; it parses, with a scheme and a port of at most 65535; two hex digits
  after each `%`; for `http` and `https` one `@` at most before the path, `//` with a host, and
  no `%` in the host. Other schemes, `ws`, `wss` and `ftp` included, need no host.
- A payment poll in `openbanking` ends on `TransactionStatus.IsFinal`
  (`ACSC`, `ACCC`, `RJCT`, `CANC`), the same set as in the Rust SDK; an authorisation poll
  ends on `SCAStatus.IsFinal` (`finalised`, `failed`).
- Types that hold tokens, keys or personal data implement `slog.LogValuer` to mask them,
  and `fmt.Formatter` with the same view (through `internal/redact.Format`), so `%v`,
  `%+v` and `%#v` print what slog prints. Both methods have value receivers, so that a value
  is masked as well as a pointer, at the price that slog logs a panic text for a typed nil
  pointer and the caller checks for nil; `auth.CorpAuthMaker` and `webhook/relay.Relay` are
  the exceptions, and the same test lists them. A test in `internal/redact` checks that every
  type with `LogValue` has `Format`, that no struct inherits one by embedding, and that a
  named list of a masked type has both: its `Format` (`redact.FormatList`) prints
  `[a b]`, because fmt does not reach the elements of a list behind a nested pointer for
  `%s` and `%q`. slog does
  not consult the `LogValue` of a nested field, so a type that holds such data masks
  itself as a whole; for the API packages with nested types (`acquiring`, `installment`,
  `openbanking`, `corporate`, `business`, `bank`) the same test checks that a struct with a field
  of a masked type has `LogValue` too. JSON is the wire format and is not masked, except for
  the types that only hold a credential (`TokenAuth`, `MTLSConfig`). fmt does not call methods
  on unexported fields, and for a verb that does not fit it dereferences a pointer to a struct.
  So `monobank.Client` keeps its authorizer behind a pointer to the interface, and
  `installment`, the authorizers and `laravelmonobank.Monobank` (its webhook path secrets) keep
  a token or secret behind a pointer to a string; fmt prints both as an address for every verb
  (the corporate key's scalar is itself a pointer). Reflection-based dumpers that bypass
  methods are not covered. The optional request logger writes method, URL, status and duration,
  and a URL can contain an account id.

## Webhooks and callbacks

`internal/bodyread` applies one read deadline to the whole body (10 s by default) for the
SDK handlers and the relay API; a body that does not arrive in time or breaks off is
answered 408 (in the relay API with one text for both, as `relay/1` has it). The receivers
of the bank's requests set the limits before their first check: an answer given before the
body is read closes the HTTP/1 connection (over HTTP/2 only the stream ends). The deadline
is cleared once the body was read to its end and stays after a failed read, so it also
bounds what net/http reads before it sends the answer. A `Content-Length` over the limit is
refused without reading: 413, in the relay API its own answer for a body that is too large.
A deadline set by middleware is replaced. A method a receiver does not take is answered 405
with `Allow`; only the personal one takes `GET` and `HEAD`, as only its spec describes a
check with `GET`. Where the deadline cannot be set, the body is read without it and the
server's own
timeouts apply. The routes of `laravelmonobank` are mounted with `Router.Handle`, so the handler
reads the body there too, before Laravel parses it: a signed body Laravel would refuse with its
own 400 reaches the handler, and its answers and limits hold. Laravel's `SERVER_BODY_TIMEOUT`,
how long a body may go without new data, applies as well; the earlier of the two ends the read.

`personal.Client.SetWebHook` and `corporate.Client.SetWebHook` check the address before
they send it (`internal/webhookurl`): it has to be https, or http on loopback, with a host
and a port that can exist, without whitespace, userinfo or a fragment. An address is sent as
it was written or refused, never rewritten, so one that may be read as another address is
refused: a backslash or invalid UTF-8 anywhere; a `%`, an invisible character (Unicode
category Cf, `Variation_Selector`, `Other_Default_Ignorable_Code_Point`), a full-width one or
any other outside ASCII that is not a letter, a decimal digit or a mark in the host, but for
U+00B7, U+3007 and U+30FB, which names have; the digits U+1D7CE to U+1D7FF and U+1FBF0 to
U+1FBF9 there, which are read as ASCII ones; a number that is not a whole IPv4 address as its
last label; a label with right-to-left letters or Arabic-Indic digits that has a letter of
another script or does not begin with a right-to-left one (RFC 5893, section 2; the rest of
that rule is not checked); a segment `.` or `..` in the path, also as `%2e`. Letters that
only the UTS #46 table maps, such as U+2102, still pass; the `xn--` form of a name always
does. The relay applies the same check to its targets and to `IngressURL`; its host and
port are written as for a target registered over HTTP. A target already in its state file is
held back with a report and does not stop the start. An empty address is refused too,
because to the bank it means "remove the webhook"; `DeleteWebHook` sends it on purpose. A
refusal is a sentinel error whose text does not contain the address, because its path may hold
a secret.

`personal.Client.SetWebHookWithFilter` is the same request with a `filter` member, for a
relay that takes targets over HTTP: `POST /personal/webhook` reads `{"webHookUrl",
"filter"}` (protocol `relay/1`). The bank does not know the member and ignores or refuses
it, so the method is for the base URL of a relay. The filter is a `json.RawMessage`, not
a `relay.Filter`: the tests of `webhook/relay` import `personal`, which makes an import
cycle the other way, and a caller marshals the `Filter` it has. The SDK does not read the
filter and sends its bytes. It checks the address first and as `SetWebHook` does, then
refuses an empty, blank or null filter, and text that `encoding/json` would not marshal
(the trimmed whitespace is that of JSON, no more), with `ErrInvalidWebHook` and a text
that quotes neither. A wrong filter is the relay's to refuse (`400 BAD_FILTER`, `403
OUT_OF_SCOPE`). `SetWebHook` for the address the relay already has keeps its filter,
and `{}` is a filter that lets everything through again. The relay answers
`{"errCode", "errText"}`: the code is in the `ErrorCode` of the `monobank.APIError`, the
text in its `ErrorDescription`. The request is the one of `SetWebHook`, so its retry
rules are too: a `POST` without an idempotency key is sent once.

`business.Client.SaveWebhook` uses the same check for `TokenURL` and `HookURL`, but
stricter, as corp-api asks: both are required and https only, loopback included. It also
refuses a `Login` or secret that is blank or not UTF-8 (`encoding/json` would replace the
bad bytes and register a different secret) and a `SigningSecret` equal to `TokenSecret`.
Every local refusal matches `business.ErrInvalidWebhook` and names the field and the rule
(for example `TokenURL: the scheme must be https`), never the value.

In the other direction, `acquiring.SignMonoPayOrder` signs an order for the monopay button
with the merchant's own P-256 key. It is a package function: it sends nothing and keeps no
key. It takes the serialized order and signs and encodes those same bytes, so it refuses
whitespace around the JSON rather than trim it.

Each API signs differently, so each verifier lives with its API:

- personal: ECDSA on secp256k1 against the bank's key, in `webhook` (the spec does not
  document this signature; see the package godoc for the source);
- acquiring: ECDSA on P-256 against the merchant's key, in `acquiring`;
- Покупка частинами: HMAC-SHA256 of the body with the store secret, in
  `installment.Client.VerifyCallback`;
- business: HMAC-SHA256 with the company's signing secret over the time, the ids, the type
  and the body, in `business.WebhookHandler`.

`webhook` and `acquiring` also ship an `http.Handler`. It checks that `X-Sign` is there and
has the form of a signature of its API (401 otherwise), then reads a size-limited body,
verifies `X-Sign` over the raw bytes, parses the event, filters out repeated deliveries
(unless the caller set `NoDedup`), and calls the caller's function. A personal event
the bank signed that `Parse` refuses, or one without an id, a time, an amount or a
currency, which would look like an empty payment, is answered 200 (500 when `OnUnparsed`
fails), not 400, which would only bring it back and switch the webhook off: it goes raw to
`OnUnparsed` with a reason built from the decoder's expectations and the body's JSON kinds,
never from the decoder's error text, which can quote a value. The deduper keys it by the
body's SHA-256. With `Accounts`, its account is read from the body as the relay reads it
(`internal/eventjson`); one that can be read and is not listed skips `OnUnparsed`, one that
cannot be read reaches it. A body whose `type` is a string other than `StatementItem` is an
unknown type whatever its `data`, and goes to `OnUnknownEvent`, or to its older form
`OnUnknownType`, which cannot return an error; without either `OnError` hears of it. The
final state of a payment, which the personal spec sends to the token's webhook when the
payment has no `callbackUrl`, has a `paymentId` and no `type` and goes to `OnPayment`. The
spec does not say whether that request is signed; without a valid `X-Sign` it is refused
like any other. The deduper has the hash of both bodies as the key.

The acquiring handler does the same with an invoice state it cannot read or that lacks
`invoiceId`, `status`, `amount` or `ccy`, or has a refund without a `status`: it goes to
`OnUnparsed`, and without that function the answer is 400 and `OnError` gets the reason and the
link. It is not 200, as nobody would have the event.

So do `installment`, `corporate.BankRequestHandler` with `X-Sign` and `X-Key-Id`, and, with
all its `X-Bank-*` headers, `business`. An answer given before the
body is read closes the connection (`bodyread.Begin`). Only the personal and the corporate
handler have to know first whether the body is empty, as an empty `POST` is answered 200
whatever its headers are: `Body.Empty` goes by `Content-Length`, and for a body without one
reads a byte for at most 1 s, or less under a shorter `BodyTimeout` or server `ReadTimeout`.
Behind a `ResponseWriter` that cannot set a read deadline only the server's `ReadTimeout`
bounds that.

In every handler what a signature covers is acted on only after it verified: until then no
function but `OnError` is called, the deduper is not asked and the delivery takes no place in
a queue. The monoKEP callback below is the one exception: it carries no signature, and only
an id is passed on.

The personal report fills the fields
of the issue form `undocumented.yml` (shared with monobank-rs; kind `unparsed`, place
`webhook:statement`, the title naming the field path): it replaces every value
with its JSON type, keeps only keys that are JSON names of the SDK's own types (built from
their struct tags) and a `type` that is a known constant, and is cut so the prefilled link
stays under 6 KiB. The public key
comes from a provider the caller passes in; the handler caches it and throttles
refetching (the next call 30 s after a success, 5 s after a failure), so requests with a
wrong signature cost at most one call to the bank per 30 s while the bank answers. A key
fetch of a handler goes outside the client's rate limiter: `internal/keyfetch` marks that
one request, retries included. A direct `ServerKey` or `PubKey` waits for a slot. The
constructors do no I/O: the key is loaded on the first `POST` that needs it, or when the caller
calls `Warm`, which is recommended at startup to fail early and to keep the fetch out of the
first delivery. A `GET`, another method, an oversized body or a missing `X-Sign` is answered
without the key; while it cannot be fetched, a `POST` gets 503. The personal handler also
answers an empty `POST` (zero bytes, the test request the corporate spec describes for a
webhook address) with 200 whatever its `X-Sign` is, again without the key, and calls neither
the deduper, the relay nor the caller's functions; the personal spec describes a `GET` check
instead, and monobank support (December 2026) said no test request is sent when the personal
address is set. A body of one space or `{}` is not empty and is verified as any other.
Concurrent requests share one fetch, which is not tied to the request that started it. A
request waits for it until 3 s after its arrival, inside monobank's 5 s budget for the whole
response, and is then answered 503; `Warm` waits until the caller's deadline, or 10 s. The
fetch itself goes on for up to 45 s (for `Warm`, until a later deadline of the caller), and its
key serves the next delivery. A provider that never returns is abandoned at that bound; after
four such calls the handler stops calling it until one returns. Both handlers share this logic
through `internal/keycache`. A signature that no key can verify (not base64, or not of the
length or form its API uses) is refused with 401 before the key is needed.

`corporate` has a third handler, `BankRequestHandler`, for corporate webhook events. It uses
the same key cache and the same 503 rule below, but it does not parse: it passes the
verified raw body to the caller. It deduplicates like `webhook`, with the types of that
package, and the key is `bank-request|` with `statementItem.id`, which the spec names for filtering
repeats out, or with the body's SHA-256. The prefix keeps it apart from the keys of
`webhook.Handler`, so one store can serve both and each handles an event once. With `Accounts`
set it reads only `data.account` of a body with `"type": "StatementItem"`, the event the spec
describes; such an event without an account, other bodies and event types added later pass
unfiltered, as only the raw body is passed on and the caller can judge it. The handler is not
meant for a monoKEP callback, which has a handler of its own (below). Unlike the personal
handler, `BankRequestHandler` requires `X-Key-Id`, as the corporate spec does, and accepts only
the 64-byte `r||s` signature. Like the personal handler it answers an empty `POST` (the bank's
test request when the webhook is set) with 200 whatever its headers are.

`corporate.SignatureCallbackHandler` serves the request to a monoKEP callback URL
(`SignatureCreateRequest.CallbackURL`), on a path of its own. The spec (v261113) does not
mention a signature; monobank staff said in the developer chat on 2026-12-14 that the
callback carries no `X-Key-Id` or `X-Sign`. So the handler checks none, reads a single
`requestId` with `internal/eventjson` and passes on nothing else: the documents and their
status are not given to the caller, who ignores ids not received from
`Client.SignatureCreate` and reads the state with `Client.SignatureStatus`. An id with a
control character or over 1 KiB is refused with 400. `OnRequestID` runs like `OnRequest`
above, bounded by `EventTimeout` (30 s) and not by the request, but repeats and parallel
callbacks of one id are not merged. For `WaitForHandlers` a callback counts while
`OnRequestID` runs, as it has no signature to check first. A callback may never arrive, so the
caller also polls the state while the request is valid (72 h).

`installment.CallbackHandler` serves Покупка частинами callbacks. Its signature is an HMAC
with the store's secret, so it needs no key cache: it checks the form of the `signature`
header, reads the body, checks the signature with `Client.VerifyCallback`, parses the body with
`ParseCallback` and passes it to `OnEvent`. It serializes callbacks by `order_id` within the
process, and `OnEvent` gets the same detached context, bounded by `EventTimeout`. Deduplication
works as in `acquiring`: the same default, options (`Dedup`, `DedupContext`, `DedupClaim`,
`NoDedup`) and answers; the package has its own copies of the types, as `webhook` and
`acquiring` do. The key is `order_id|state|order_sub_state` (`DedupKey`, the key of
monobank-rs), built from the parsed callback after its signature verified. The signature covers
no time, so the deduper does not stop a replayed callback; the godoc says to read `OrderState`
before acting. The spec documents neither a timeout for the answer nor redelivery after an
error, so the godoc points to polling `OrderState` for a callback that did not arrive or
failed.

`business.WebhookHandler` receives the payment events of corp-api. The bank sends a bearer
token, issued by the company's token endpoint (`business.TokenHandler` below, or the
application's own), and signs the `X-Bank-*` headers with the body. Who holds what:

| State | Owner | Limit |
|---|---|---|
| access tokens and their expiry | `Tokens`, asked on every delivery with well-formed headers: `TokenHandler.Tokens` computes them, or the application stores them | 3 s per call |
| signing secrets | the handler, a copy made by the constructor | - |
| processed keys | the application's deduper, or the handler's `MemoryDeduper` | 100 000 keys |
| processed keys the store failed to record | the handler | 1024 keys |
| payments being processed | `internal/keylock` | concurrent requests |

The handler's state is behind a function value, so printing a handler, or a struct that
holds one, shows neither a secret nor a payment id.

The checks run in this order, and the first that fails gives the answer: method (405);
bearer token present (401); signature version present and well formed (401); the other
headers (401; skipped for a version the SDK does not know, which may have others); `Tokens`
gave at least one (503); the token is one of them (401); signature version known (503); body
size (413) and a body that broke off (408); signature with any of the secrets
(401); time within 300 s (503). The bank repeats a delivery after a timeout, a connection
error, a 3xx, 408, 429 or 5xx, and never after another 4xx. So 401 is kept for what a repeat
cannot fix, and what can pass later (no tokens after a restart, a clock that is off, a newer
signature version) is answered 503. The time is checked after the signature, so only a
genuine delivery is asked for again. `Content-Type` refuses nothing; an unusual one goes to
`OnError`. The answer's body has a fixed text; the header's name and the difference between
the clocks go only to `OnError`.

A verified body in which an object, at any depth, has a key twice is an event the receiver
cannot read, in `webhook`, `acquiring`, `business` and `installment`: which value the bank
meant is not known. `undoc.Registry.RepeatedKey` finds it in one pass over the tokens. Names
of the model count as one key in any letter case where `encoding/json` reads the body, and
exactly in `business`, which reads exact names; keys the model does not have, and those of a
map, are compared exactly. The reason has the names of the model; for any other key it is
`the body has a key twice`, as in monobank-rs.
`Parse`, `ParseWebhook` and `ParseCallback` refuse such a body too. The relay gets the body
as it came and the event with the last value, so what it selects does not depend on this.

A verified body of `business` is read by a table of fields over `internal/eventjson`, not
`encoding/json`: a missing `reverse` must not read as `false`. A blank id, `currencyCode` or status
cannot be read either, and the first of them in this order is the reason; an unknown currency
code is given as it came. What cannot be read goes to `OnUnparsed`, which is required, because
a 200 is final. Each body has its own buffer, so the application may keep it.

Unlike in the other handlers deduplication cannot be switched off (there is no `NoDedup`).
A deduper whose check fails is answered 503, a temporary failure, as in the other handlers;
an unknown claim state stays 500. It is `MemoryDeduper` unless one of `Dedup`,
`DedupContext` and `DedupClaim` is set (the package has its own copies of the types). The
keys are `id|status|reverse|type` for a payment and `body|type|sha256` for an
unread body, the same as in monobank-rs. Keys do not expire, as the bank does not say for
how long it repeats. Events are serialized by payment id, not by key, so `PENDING` and
`DONE` of one payment do not run at once. The context of the caller's function, `Complete`
and `Release` are as described below for `webhook`: when the bank hangs up after 15 s, the
function still finishes and is recorded.

`laravelmonobank` mounts this receiver as a bare POST route when its `OnEvent` is set. The
path is public, as the handler checks the token and the signature
itself. The application serves the token endpoint and supplies `Tokens`; an error of its
functions goes only to `OnError`, never to Laravel's log.

`business.TokenHandler` is that token endpoint. It holds only an immutable copy of the
`Login` and `TokenSecret` pairs, behind a function value as above: no store, lock or
goroutine. A token is HMAC-SHA256 with `TokenSecret` as the key over the label
`monobank/business/token/1`, the number of the minute and `Login`, so every instance with
the same secret computes the same tokens, also after a restart. `expires_in` is 600 s.
`Tokens` returns, for each pair, the tokens of the current minute, the 11 before it and the
next one: a token issued at any second of a minute lasts over its `expires_in` and at most
12 minutes, and an instance whose clock is up to a minute behind accepts it. Several pairs
are for replacing the secret: the old one stays because the bank may still ask for a token
with it. It does not extend an issued token, so the godoc says to call `SaveWebhook` when no
delivery waits for a repeat, and to remove the old pair at least 30 minutes after that call
succeeded. A new number in the label is for a change of the rule.

A request is read by `internal/eventjson`, which sees a repeated name and does not ignore the
case of one. The answers are 405 (method), 413 and 408 (body, at most 64 KiB), 400 (not an
object, or a field missing, empty, repeated or not a string) and 401 (unknown pair). The
digests of both fields are compared with those of every pair in constant time, without an
early exit. `Content-Type` refuses nothing, as in `WebhookHandler`. The constructor
refuses a `TokenSecret` under 32 bytes.

In the handlers that verify with the bank's public key (`webhook`, `acquiring` and
`corporate`), a signature is answered 401 only after it failed against a key fetched after
the request arrived (`keycache.Cache.Mark` and `Refresh`; for personal webhooks this check
runs when `X-Key-Id` differs from the cached key). When the throttle allows no such fetch yet, or
the fetch fails, the answer is 503, so monobank delivers the body again when a newer
key can be fetched. This includes the first 30 s after `Warm`: a request with a wrong
signature then gets 503, not 401. Every rejected `POST` is reported to `OnError`, without
the body.

The personal and corporate handlers take an optional list of accounts (`Accounts`). An
event on another account is checked after the signature and answered 200, never an error
code, without the deduper or the caller's function, and goes to `OnOtherAccount` (a personal
event `Parse` refuses has no parsed value to give it and goes to `OnError` with
`ErrUnparsedOtherAccount`). A nil list
passes every event; an empty one is a constructor error.

The caller's function (`OnEvent`, `OnRequest`) runs on a context that keeps the request's
values but not its cancellation, bounded by `EventTimeout` (30 s by default, under the 60 s
after which monobank delivers a personal event again). monobank hangs up after 5 s; without
this a database write in the function would stop halfway and the event would not be
recorded. The corporate webhook retries right away, so its first retry can arrive while the
first `OnRequest` still runs; the retry waits for it and finds the event recorded. Nothing
from the deduper's check on ends with the request, so once a delivery holds its key, a
hang-up cannot leave it claimed but neither completed nor released.

The function's context is made just before the function runs, so what comes earlier takes nothing
from `EventTimeout`. The earlier steps have limits of their own. Waiting for a concurrent
duplicate runs on the request's context, and until 3 s after the delivery arrived
(`keylock.Left`): then the answer is 503, `OnError` hears of it, and the bank repeats the
delivery. The 3 s are one budget of a delivery: the wait for the bank's key (`keycache`) and
those of the relay end by then too. A store call before the function gets at most 2 s on a
detached context; a check (`Has`, `Claim`) that fails or takes longer is answered 503. In
`webhook` several come before the function, the deduper's check and those of the relay's
`Options.Record`, and they have a limit together: until 4 s after the delivery arrived, or until
they have used 2 s, whichever is later. The first lets slow stores use the time there is, the
second leaves 2 s to a delivery that waited 3 s for the key. The limit travels as a value of the
context (`dedupclaim.Share`), not as its deadline, since the relay's waits between the calls have
limits of their own; the function's context does not have it. The limit ends when the handler's
call of the relay returns, so a `Forward` that keeps the context for later starts a new one. Two
calls have a least time whatever was used before. `Record.Has` has 0.5 s, in which a quick store
answers, so a slow deduper does not cost the event. `Record.Add` has 1 s after the event was
queued, since without the record the event would be relayed again after a restart. So the
deduper's check is over within 3 s + 2 s of the arrival, the bank's 5 s, `Record.Has` within
5.5 s, and the function starts within 6.5 s. Two things can add to that: a body may take
`BodyTimeout`, longer than the 3 s, and for `OnUnknownType`, which runs although the deduper
failed, the release of a failed claim comes before the relay and may take 2 s. Each call after
the function (`Add`, `Complete`, `Release`) has 2 s of its own. The limits only end a context: a
store that ignores it is waited for. A `Claim` that failed may have taken the key.
`internal/dedupclaim` releases it when `Claim` gave its token with the error, in 2 s more, so
that 503 can come after 7 s; without one it could be another replica's, so it is left to the
store's lease. A free key is taken however late it is. The direct calls of monobank-rs have the
same limit.

The handler answers only after the function returns. `http.Server.Shutdown` waits for that
over HTTP/1, but over HTTP/2 not once the sender has closed the connection. So each receiver
counts its deliveries (`internal/inprogress`), and `WaitForHandlers(ctx)` waits until none is
left or `ctx` ends. A delivery counts from the moment its signature is verified until the
function has returned or panicked and the result is recorded; a request whose signature does
not verify never counts. It stops nothing, and a delivery that arrives meanwhile is waited for
too. The goroutine that builds a report of undocumented behaviour is not counted.
`laravelmonobank.Monobank.WaitForHandlers` does it for the routes the package mounted, in turn
within one `ctx`. Laravel's own server does not need it, as it speaks HTTP/1 only and its stop
waits for the handlers up to `SERVER_SHUTDOWN_TIMEOUT`; the package adds no shutdown tick.

The dedup key of a personal webhook is the transaction id. An acquiring webhook has no
delivery id, and a redelivery repeats the signed body, so the acquiring handler keys a
delivery by the invoice id and the SHA-256 of the verified body.

`webhook`, `acquiring`, `corporate` and `installment` deduplicate by default: when none of `Dedup`,
`DedupContext`, `DedupClaim` and `DedupToken` is set, the constructor gives the handler its own
`MemoryDeduper`, because every receiver has to expect a repeat. It is per handler and per
process, so several replicas or a restart need a store of the caller's. `NoDedup` turns
deduplication off; together with a deduper it is `ErrDedupConflict`.

Unless `NoDedup` is set, deliveries with the same dedup key are serialized within the
process (`internal/keylock`), and in `acquiring` all states of one invoice are, with
`NoDedup` too: the docs tell the shop to compare `modifiedDate` with what it stored, a read
and a write that two states must not do at once. That orders nothing and does not reach other
processes, so the comparison stays the shop's. A repeat that arrives while the first is still in the
caller's function waits and then finds the event recorded. 3 s after it arrived, or when its
request ends, it is answered 503, so monobank delivers it again. This does not cover several
replicas; the godoc of `Dedup` says so. For several replicas there is `DedupClaim`
(`ClaimDeduper`): checking and recording are one atomic `Claim` in the shared store,
which answers acquired, done or busy. Busy is answered 503 without the caller's function;
a function that returns an error releases the claim and is answered 500, one that panics
releases it and the panic goes on as a panic of the handler (`net/http` aborts the
response: the connection on HTTP/1.x, the stream on HTTP/2), a successful one completes
it. A claim that is never completed or released is the store's to expire after a lease.
`DedupToken` (`TokenDeduper`) is the same with a token: `Claim` returns it and `Complete`
and `Release` get it back, so a store can refuse a holder whose lease ran out and whose key
another replica has now. Internally every deduper goes through that path; the other three
are adapted to it.

`MemoryDeduper` (in `webhook`, `acquiring`, `installment` and `business`; `corporate` uses
that of `webhook`) is a thin type over `internal/memdedup`: an LRU set whose zero value is
ready to use, with a capacity of 100 000 (about 13 to 25 MB when full, by the length of the keys;
it grows as keys come). It forgets its least recently used key at capacity and everything on
restart, so a repeat whose key was forgotten runs the function again. When a key used within
the time in which the bank repeats a delivery is forgotten (11 minutes for `webhook` and
`corporate`, 20 for the others), the handler tells `OnError`, at most once in that time and
without the key. It implements `TokenDeduper`; its claims are kept apart from the keys, have
no lease and are never forgotten.

A deduper whose store can fail (`DedupContext`) fails closed: an error from its check is
answered with 503 without calling the caller's function, because a
later redelivery is better than a second payment, and 503 says that the failure is
temporary. The same goes for an error from `Claim`; an unknown claim state, a mistake in
the implementation, is answered 500. An error when recording after the function succeeded is
still answered with 200; the handler remembers the key in memory and then reports the
error to `OnError`, so this process does not run the function for it again, while other
processes and a restarted one only see the store.

`internal/apphook` calls `OnError`: a panic in it is recovered and changes no answer, as in
the relay. A panic of any other function of the application is reported to `OnError`,
without its value, and goes on to net/http.

The relay escapes the host of a target with `internal/banktext` in error reports and keeps the
original value for addressing. The ids and owners in the state file are checked when it is
loaded: a row where one of them is not valid makes `New` fail, so a report names only valid
ones. Of the bank's error code, only a short ASCII one is shown when adopting a webhook.

`webhook/relay` holds the filter of the webhook relay protocol `relay/1`, which
monobank-rs implements too; both must select the same events. It reads filter JSON token by token
into a tree that keeps repeated keys, because `encoding/json` matches names without regard
to case, keeps the last of two equal keys, reads `null` into a pointer as "unset" and takes
`-0` for an `int64`, and the protocol refuses all four; it also refuses a lone UTF-16
surrogate escape such as `\ud800`, which `encoding/json` reads as U+FFFD. A filter is matched
against the raw event body, not `bank.Transaction`, which cannot tell an absent field from its
zero value: an event without a field the filter tests does not match it. Of the body only
`type`, `data`, `account`, `statementItem`, `amount`, `currencyCode`, `mcc` and `hold` are
read, as monobank-rs reads them; a key that is absent, of another JSON type, out of range or
repeated in its object fails only the filters that test it, and a body without the string
`type` `StatementItem` passes only the empty filter. Events are read leniently, unlike filters,
by `internal/eventjson`: the body only has to follow the RFC 8259 grammar, and invalid UTF-8, a
lone surrogate, a number nothing can hold or any depth of nesting in a value that is not read
does not hide the keys that are (the handler's age check reads the time the same way). Skipped
values are checked with a stack on the heap, so nesting has no limit.

The relay is an option of the handler, not a wrapper around it: `webhook.Options.Relay`
is an interface (`Stopping`, `Forward`) declared in `webhook`, which `relay.New`
implements, so `webhook` does not import `relay` and the signature is checked once. It is
sealed by a third method whose parameter type is in `internal/relayseal`, so nothing
outside the module implements it; unsealing later breaks nobody, sealing later would. The
handler calls `Forward` after the signature and the age check (`MaxEventAge`, 24 h with a
relay), after the id is claimed (unless `NoDedup` is set) and before the caller's
function; an error from it releases the claim and is answered 500 (503 while stopping, and
503 when the relay's record store cannot be asked or when
`Forward` waits for a concurrent delivery of the same event until 3 s after this one arrived:
temporary failures), so the
bank delivers the event again. `Forward` marks those two errors with `relayseal.Temporary`,
which the handler finds with `errors.As`; the type is internal, so the public API did not
grow for it, and the store's error and the context error stay reachable through
`errors.Is`. A signed body `Parse` refuses is given to `Forward` too
and then to `OnUnparsed`. `Forward` never waits for a target: it asks the account rule (below),
checks its own record of relayed events (`relay|<data.account>|<statementItem.id>`, as
monobank-rs keys it; monobank support (December 2026) said a transaction id is unique across
the client's accounts, so the id alone identifies a transaction, and the account stays in the
key for monobank-rs compatibility; the body's SHA-256 for an event without an id; in memory and
optionally in a `ContextDeduper`), serialized per key with `internal/keylock`, and queues the
event. The targets are chosen twice. The first choice only ends `Forward` early when nobody
needs the event. The final one, in `enqueueAll`, is made under the hold of `api.mu` under which
the event is queued, with no wait between, so a change of the targets comes before both or
after both: while another URL takes a slot, the event is queued for exactly one of the two.
Queued is not delivered: what the old URL has not sent when the new one is saved is dropped and
reported, not moved. `Match` is the caller's function and is never called under a lock: its
answers are kept from the first choice, and a target that a changed filter brings in later is
asked with `gate` and `api.mu` released, before the choice is made again. Only the lock of the
event's record key is held then, which nothing but a repeat of the event waits for. If nobody
needs the event by then, it is not recorded, so a later delivery of it can still be relayed. A
repeat of an event already queued, such as the bank's redelivery after a failed `OnEvent`, is
not queued again.

An event at the hop limit, or with a malformed counter, is processed and not queued. Its
record key goes into `Relay.held` (`internal/memdedup`, the last 10,000, in memory only).
For an event the deduper knows, the handler calls `Relay.ForwardRepeat`, which drops it at
once unless its key is held. The method is not in the `webhook.Relay` interface, and its
parameter type in `internal/relayseal` keeps it for this module: a type that embeds
`*relay.Relay` and has a `Forward` of its own gets only new events there. So
when the event comes again, verified and with a counter below the limit, it is queued once,
and the caller's functions do not run again; the key is taken out
when the event is queued or found in the record. A loop still ends:
its counter only grows, and an event queued before is in the record. The set belongs to the
relay and not to the handler, so handlers that share a relay share it.

The account rule (`accounts.go`) keeps the owner's ids from client-info, and the last 1024
ids that a read showed to be someone else's, under a lock of their own (`owner.mu`), held
for a look or a change only. An account in either set is answered at once, whatever the
context or the time and also while a read is in progress. For another account the event
starts a read or joins the one in progress (`ownerRead`, one at a time), and waits for it
until 3 s after the event arrived. An event with less than 100 ms of that left starts none.
The read has a goroutine and a limit of its own (5 s), because the next one is a minute away:
an answer that comes after its event has given up updates the ids all the same. With a
`*personal.Client` it is one request (`internal/noretry`); a reader of the caller's own gets
the context without that mark, because it may make other calls with it. What a read
lists is added to the known ids: an id never changes owner, so an answer without it takes
nothing away. What it does not list is someone else's only for events that arrived before the
read began; a later one may be of a jar made since. An answer without accounts is a failed
read that tells nothing about the ids it lacks, but those it names, and its clientId, are
used. The reason of a failed read is in the reports of the events that waited for it and of
those that come within the minute; the read itself reports nothing. An event whose account
stays unknown (the time ran out, the read failed, or the last one was under a minute ago) is
not relayed and is one report to `OnError`, without the id; one of an account known to be
someone else's is silent. While the relay is stopping, the former is refused with 503 like the
event of a known account, and not reported. The account-token check reads the owner's clientId
from the same place, under the same limit.

`relay.Options.API` adds the relay's HTTP API (`Relay.APIHandler`, at the root of its own
host because monobank SDKs drop a base URL's path). Every credential travels in `X-Token`
and is recognized in a fixed order: a relay key (`mrk_` + 10-character id + `_` + 43
characters, parsed by position; stored as its SHA-256), the admin secret (kept as its
SHA-256; `New` refuses one with a space or a tab at either end or another control
character anywhere, because no header carries it), the account's token (only with
`AccountCheck`: the relay asks the bank's
client-info with it, at most once per 5 s for the whole relay and without any
`monobank.WithRateLimiter` from its `Options`, and caches the answer by the
token's SHA-256; a token the bank accepted in the last 24 hours, remembered in memory by
its SHA-256, at most 1024 of them, does not wait for the 5 s; a value that cannot be a
monobank token, longer than 128 bytes or with a character outside
`A-Z a-z 0-9 - _ . ~ + / =`, is refused without asking the bank). Digests are compared in
constant time. Failed credentials are counted
per client address before the credential is looked at, and an attempt counts while it is
checked, so parallel attempts cannot pass the limit together. From a limited address only a
valid relay key is accepted, checked in memory and not counted. The limiter holds only
clients with failures in the last minute or an attempt in progress, in the order of their
last failure, so a full table (10 000) forgets the oldest without a scan. The address is
`RemoteAddr`, or from `X-Forwarded-For` only behind `TrustedProxies` (a hop may carry a
port; a hop that is not an address is counted per proxy). `New` refuses an IPv6 prefix over
the whole IPv4-mapped range, such as `::/0`, which would match no IPv4 proxy. The account
check takes the expected `clientId` from `Options.Owner` when `ClientID` is empty, and refuses every
account token while the two disagree; of the bank's answers only 401 and 403 refuse a token, and
any other answer holds back checks of that token for the bank's `Retry-After` (5 s to
5 minutes), a client-info with a top-level member twice or not in UTF-8 included.
A 403 with an HTML page (`Content-Type: text/html`), or with another body that
is not JSON, is such an other answer, but it holds back the checks of every token, because
the bank's edge sends it when it blocks an address: until the same wait has passed, a check
that needs the bank, also of a token remembered for 24 hours, gets 503 `BANK_UNAVAILABLE`
with the time left in `Retry-After` and without a bank call. An answer still cached applies
as usual. This pause is one value for the whole relay; it counts no failed credential and
leaves the 24-hour memory as it is. Another block page starts it again, and of two that
overlap the later end counts. No `503 BANK_UNAVAILABLE` counts as a failed credential.
Bank calls are bounded by the relay-wide interval for tokens not remembered, and by the
answer kept and the per-token lock for the others. A bank call in progress does not end
when the client that asked goes away, only at its own 5 s timeout, so its answer and the
wait it implies are kept either way; a request whose context has ended by then is not
served. The wait for
the per-token lock does end with the client, and a client gone before the call starts none.
The call runs on the goroutine of the request, so `http.Server.Shutdown` may wait for it, and
`Relay.Shutdown` does not; an answer that comes after `Relay.Shutdown` is not kept.
A 403 with no body refuses. Request bodies are
read with one `json.Decoder` token pass at the top level and the filter re-read from its
exact bytes by the filter's own reader, so a repeated or case-variant field cannot turn a
filter into "unset". Keys are kept in a state file replaced atomically (temp file `0600`,
`Sync`, rename, directory sync). `parseState` reads it with the filter's own JSON reader, not
`encoding/json`, so that a damaged file stops `New` and no missing field is read as "unset":
all fields but the two the writer leaves out when empty are required, and an error has the
field and the entry's index only. A negative `expiresAt` is refused too.
One over the maximum, 253402207200 as in monobank-rs, is read as the maximum, and a
target whose URL the rules now refuse is held back.
Files that relays wrote are in `webhook/relay/testdata/interop`, for the tests of both SDKs.
Changes of the keys are made one at a time, the write
included, under a lock that key checks do not take, so a slow disk holds up only other
changes. A new or changed key is put in memory once the file has it; a revocation is in
memory at once and is undone if it cannot be saved. Errors that do not undo a change are
reported after that lock is released, so `OnError` may change keys. An expired key is treated
as revoked: dropped at the next change, when a delivery to one of its targets is due, and at
load. The rules for target addresses are in `address.go`; targets registered over HTTP use
them: IPv4 outside
the protocol's list of ranges, IPv6 only in `2000::/3` (less `2001::/23`, `2001:db8::/32`
and `3fff::/20`) and `64:ff9b::/96`, with NAT64 and 6to4 addresses checked by the IPv4
address they carry, IP literals in canonical form, and a dialer that resolves and checks
on every connection. It checks all addresses of the host before it dials any, then tries
them in the resolver's order, the next one when one fails or has not answered for 300 ms
(`targetDialer.race`); the first connection wins, and the whole takes 5 s at most. The table of
answers and error codes is in the package documentation ("HTTP API"). An error text quotes the
name of an unknown field as a JSON string, cut to 64 characters, as monobank-rs does in body
errors (`BAD_REQUEST`). The characters that `internal/banktext.IsHidden` names, which are also
the ones the text of a bank error escapes (controls including DEL and the C1 controls, U+2028
and U+2029, the Default_Ignorable_Code_Point characters such as zero-width characters,
bidirectional controls, variation selectors and tag characters, and U+FFF9 to U+FFFB), are
written as JSON escapes too: `\uXXXX`, lowercase hex, four digits, and a character above U+FFFF
as a lowercase surrogate pair (U+E0001 is `\udb40\udc01`), so the text stays valid JSON,
unambiguous and on one line. `quoteName` and the bank-error text call the same function, so the
two cannot drift. The set and the form are agreed with monobank-rs (monobank-rs#362, #368). The
bank-error text keeps its own form (`\u{200b}`, which is not JSON); only the set is shared. A
path with a malformed percent escape gets no protocol answer: `net/http` refuses it before any
handler runs (a plain-text 400 over HTTP/1.1, a stream reset over HTTP/2), while monobank-rs
answers `400 BAD_REQUEST` in JSON with `X-Mono-Relay`. The API starts no goroutines; one timer
callback is described under "Background work".

Targets registered over HTTP (`/personal/webhook`, `/relay/v1/targets`) and by
`AdoptExisting` are in one list with those from code, each with an owner: a key id,
`account`, `admin`, `adopted` or `static`. The list changes under the same lock as the
keys: a copy is edited and written to the state file, and only then takes the list's
place, so a failed write leaves nothing. Revoking a key stops its targets at once; they
are removed when the file has the revocation. While a revocation or the removal of a
target is being saved, events that pass the scope and the filters still enter the queues,
under the usual limits, but no new attempt starts, also for a target whose registration is
published during the revocation; an attempt in flight may finish. A job taken for an attempt
that did not start goes back to its place in the queue; past 1024 the oldest job is dropped
and counted, as always. Once the change is saved, by its own write or by another change's,
the queues are dropped, each with one report (the target's id and the number of events), and
nothing comes back; if the save fails, the store panics or Shutdown comes before it, the
target stays, a revoked key works again, and its workers and pull are woken. Pausing a target
drops its queue with such a report too. The number includes the jobs already taken from the
queue whose attempt has not begun to send: closing the target marks them (`job.lost`), and
they are not sent even if it opens again at once. An attempt being sent is not in it, because
it may succeed; if it fails and only the closed target keeps it from a retry, `finish` reports
it on its own. So closing a target loses no queued event without a report, and reports none
twice. An event that a changed filter or scope no longer lets through is dropped when its next
attempt is due, not when the change is saved: a filter widened again in time still saves it.
Such retries are due one by one, so the target sums them up by reason (`target.refused`), and
each attempt ends with a look (`reportRefused`): when the target is idle, with no job waiting
or in flight, the sum is reported, usually one report for a change. A target that is never
idle reports it with the first attempt that ends `sumFor` (605 s, the longest retry pause and
one attempt) or more after the first drop; `Dropped` is right at once. What takes the jobs
away otherwise, closing the target or `Shutdown`, reports the sum itself. The report is made
by the attempt, not by the worker, so a slow `OnError` does not hold up the target's queue.
A pull that waited when the revocation began goes on waiting and gets no events during the save:
403 once it is saved, an answer as usual, with the events queued meanwhile, if the save
fails, and 204 if its own wait ends first, with the cursor of its last look before the save,
so those events are not acknowledged and a dropped one leaves a gap in the numbers. A pull
that arrives during the save, or has its turn but has not looked yet, is answered 403 at
once. monobank-rs answers pulls the same way.
A target that another URL replaces in its slot is not held: the new one gets no events
before the save, so the old one gets them until then, and what it still has queued after the
save is dropped. Targets of an expired key get nothing and are dropped with it. When a
delivery is due and nobody has changed a key or target since, the target's worker does that
(`dropExpiredKey`): it starts nothing and waits for the lock of the changes, and an attempt
that finds the key expired puts its job back. A change being saved may give the key more time;
the key is therefore looked at again under that lock, and one that is valid keeps its targets
and the whole queue. The worker writes nothing itself: the state file loses the key at its
next write. The validation GET runs without a lock, and slots, scope and key are checked again
when the target is added. An event goes to a target if it passes the relay's account rule, the
key's scope and the target's filter; that is asked again before each attempt, so a retry due
after a change follows the change. Targets of keys and
adopted ones share an HTTP client whose dialer refuses addresses that are not globally
reachable; those of the account and the admin have their own, which
`AllowPrivateTargets` relaxes. Such a target is removed when it has had no success for
`FailureTTL` and at least three events were given up for it since it began to fail
(`target.lost`): with the time alone, one lost event, a quiet day and one more were enough.
The count is in memory only; the state file has the time. An event counts when it is given
up, not at a failed attempt, so a short outage after a quiet day does not remove a target
whose retries would succeed. A paused target is not removed, and an attempt that a pause
overtook and that fails, during the pause or after it, changes neither the time nor the count
(`job.closes`). Validation GETs are limited (`checkLimiter`): one in flight
and 10 a minute per owner, 16 in flight in the relay; past that `429 RATE_LIMITED`, with
nothing fetched or saved. The relay-wide limit of targets answers `409 TOO_MANY_TARGETS`,
that of a key `409 KEY_FULL`. A stored target that the options no longer allow is held back
at start: paused for everybody, reported by id and owner, while the file keeps the `paused`
its owner set, so options that allow it again bring it back; so does registering its URL
again once it is allowed, and until then that is refused like a new registration.
`AdoptExisting` runs one at a time. It undoes the target it added only when the bank
definitely refused the new webhook (no attempt ended in anything but a 4xx other than 408) or got
nothing of the call, and nobody edited the target meanwhile; after anything else the bank
may have switched, so the target stays and the call can be repeated. "Not sent" is reported
to a tracker in the call's context (`internal/notsent`) together with the error, so the
errors stay as they are; it counts only for a returned error that is the reported one,
compared with `==`, or wraps it alone: a join, or an `Is` method that says "same", does not
count. Those who report: `Client.Do` when no
attempt got as far as the transport (an option error, an invalid request, the authorizer,
the rate limiter, also when the context ends in it), and the address and filter checks of
`personal.SetWebHook` and `SetWebHookWithFilter`. That line is the call of the transport.
Past it, the target stays exactly when the text says that the result is unknown and
`MayHaveBeenDone` is true, a mark that `notsent.Openf` adds with the text (#702, decision of
2026-12-31, as in monobank-rs): when the client says so of the error, when an attempt that it
told the tracker of may have been carried out, which `Client.Do` marks for each one, because
the retry loop returns only the last outcome, and when nothing rules it out. Ruled out it is by
a 4xx but 408, and by a call that got no connection (`IsNotSent`), which only the transport of
net/http can show. A 429 counts only if the client told the tracker of one: another is of a
request that the relay knows nothing of. So with `WithUnsafeRetries` a 4xx after a 5xx is an
unknown result, and one after a 429 a refusal. The tracker does not see what a caller's own
`WebhookClient` sends by another path or without the ctx, so such a client returns a 4xx
`APIError` only when all its attempts were refused, and otherwise an error of its own without
one. An adoption that is given up leaves a target to delete by id, or it gets events once the
bank sends them to the relay. When the result of a call is unknown and the bank refuses the
next one, the target stays too, because the relay had it before that call. Set a `StateFile`
when adopting: without one a restart loses the old URL. Its errors have the bank's status and
error code, never the bank's text, which may repeat a webhook's URL. Changes of keys and
targets are refused once `Shutdown` was called, checked under the change lock (a revocation
also before it holds anything), and `Shutdown` waits for the one that has the lock, so the
state file is not written after it returns.

One relay at a time has a state file (`statelock.go`). `New`, once the options are checked and
before it reads anything, locks `<StateFile>.lock` (`flock`, or `LockFileEx` on Windows): the
state file itself is replaced at each save and cannot carry the lock. A relative path is made
absolute before that, once, so a program that changes its working directory later still saves to
the file it has locked. The path is not cleaned,
so the system finds the directory as it does for the rename of a save. The attempts do not block and
are 100 ms apart, on the goroutine that called `New`, so nothing is left behind after the 30 s
(the same in monobank-rs). `Shutdown` gives the lock up while it holds the change lock, after the
workers have ended: that is the last moment at which anything may write. The port of the old
process is free only after that, when `http.Server.Shutdown` closes the listener, so a new
process on the same machine tries `net.Listen` again for a while. A `Shutdown` that returns
early, because another one is at work, does not give it up, and a `New` that fails later does.
The end of the process frees it in any case; a child process does not inherit it. The lock file is
never deleted: one that waits has it open, and the next would lock another file.

| The system answers | `New` |
|---|---|
| The directory of the state file does not exist, or a part of its path is not a directory (looked at before the lock, also on a system without locks) | an error at once that wraps `fs.ErrNotExist`, not `ErrStateFileInUse`; nothing is created and `OnError` is not called |
| Somebody has the lock (also `EACCES` of `flock`, from the SMB client of Linux, and a sharing violation on Windows) | tries again, after 30 s `ErrStateFileInUse` |
| The lock file exists, and no open mode is permitted, or only reading where a lock needs writing (`EBADF` on NFS) | `ErrStateFileInUse` at once, which also wraps `fs.ErrPermission` |
| There is no lock file, and this user may not create one in a directory that exists: no permission, or a read-only file system | one warning to `OnError`, works without a lock |
| No such locks in the file system or the system: `errors.ErrUnsupported`, `ENOLCK`, `ERROR_INVALID_FUNCTION` on Windows | the same warning |
| Anything else, of opening, creating or locking the lock file: an I/O error, a full disk, too many open files; or in its place a directory, a FIFO, a socket or a device (looked at before the open, which could wait), or a link that loops or leads nowhere | an error at once that wraps the system's, not `ErrStateFileInUse`; the state file is not read (decision of 2026-12-31, as in monobank-rs) |

A missing directory is no warning, because it may be made later: a second relay would then lock
the file that the first one writes without a lock. The lock is beside the name of the state file,
so a file reached by two names (a symbolic or a hard link) counts as two files for it.
A failed creation is followed by another look, because the file may have appeared meanwhile.
Solaris, AIX, Plan 9, js and wasip1 have no such lock in `syscall`, and no lock file is made there.

Pull mode (`GET /relay/v1/events/next`, a feature of `relay/1` that `GET /relay/v1/info`
names in `"features":["pull"]`) lets a program that cannot accept connections ask for its
events with its own relay key. The wire is the same as in monobank-rs; the package
documentation has it under "Pulling events".

- **Who owns what.** The HTTP API (`api`) owns one `mailboxes` value (`mailbox.go`): a map
  from key id to mailbox, the byte count of all of them and how many mailboxes hold each
  body. It is in memory only, never in the state file, so a restart gives every mailbox a
  new epoch. A mailbox is made by its key's first pull and goes with its key, after 24 h
  without a pull, or at `Shutdown`. The value has one lock and no goroutine or timer;
  the time and the source of epochs are arguments, so all of its rules run without a
  server. `pull.go` reads the query, waits and writes the answer. Both queues and mailboxes
  hold the same `*forward`: an event is copied once.
- **Lock order.** `Relay.gate`, then `api.mu`, then the lock of a target or of the
  mailboxes, which are the innermost: nothing is called under the second but the filter of
  a key's scope. A pull begins with `api.mu` held for reading, from the check that the key
  is still there to the mailbox it makes, and a key's mailbox is removed with `api.mu` held
  for writing, so no mailbox outlives its key. While a pull waits it holds no lock, only
  its key's turn (a flag of the mailbox: a second pull is `409`).
- **How an event gets there.** `Forward` goes on when a target or a mailbox wants the
  event, and the account rule, the hop limit and the record of relayed events then apply
  to both. `enqueueAll` puts it in the mailboxes under the same hold of `gate` and `api.mu`
  as the queues of the targets, so an event is either taken before `Shutdown` or refused with 503.
  Which mailboxes want it (the key is held, has not expired, and its scope lets the event
  through) is asked again there, because the wait for client-info or the record may have
  taken seconds. A push signals the mailbox's channel, which has room for one signal, so
  one that comes between a look at the mailbox and the wait is not lost.
- **How a wait ends.** The pull waits on the goroutine of its request, for the signal, a
  timer or the request's context, and after each looks again: first at the key, then at
  the mailbox. An event is `200`. A revocation removes the mailbox once the state file has
  it and signals the pull: `403`. Expiry signals nobody: events for an expired key are not
  put in its mailbox, and the pull finds the key expired when its wait ends, or earlier
  when a change of keys or targets drops the expired keys. `Shutdown` stops the mailboxes
  right after it has set the stop flag and signals every pull: `503`. So
  `http.Server.Shutdown`, called after it, does not wait for the pulls.
- **A slow or vanished client.** An answer does not remove its event; only a later cursor
  does. A client that goes away ends its request's context, and the turn is free again; if
  the server does not notice, the turn is free at the end of the wait, at most 25 s. For
  the wait plus one second the pull moves the deadlines that the server's `WriteTimeout`
  and `ReadTimeout` set, not shorter than these timeouts; a deadline set by middleware is
  replaced. A client that stops asking costs at most 1024 events and its share of
  `MaxPullBytes`, for at most 24 h.
- **What is dropped** (past 1024 events, past `MaxPullBytes`, an event the key's scope no
  longer lets through, a mailbox removed with events in it) goes to `OnError` with the key
  id, the count and a fixed reason, after every lock is released. A pull reports once its
  turn is over and its answer is sent, so a slow `OnError` does not hold up the next pull
  of the key or this answer. A removal with a key is
  reported like the other warnings of a change, once the change lock is free.

`webhook.NewHandler` refuses a relay whose `MaxPullBytes` is less than the handler's
`MaxBodyBytes`. Only the handler knows its own limit, so it asks the relay
(`Relay.CheckMaxBody`, whose parameter type in `internal/relayseal` keeps it for this
module), and the error is the relay's `ErrInvalidAPIOptions`.

An error from the caller's function is answered with 500, so monobank delivers the event
again:

- personal: two more attempts, after 60 s and 600 s. If the third attempt fails too,
  monobank switches the webhook off. Bank support (2026-12-30) confirmed that it then has to
  be registered again to receive later transactions;
- corporate: right away, after 60 s and after 600 s, then no more; the webhook is not
  switched off;
- business: up to five attempts, four minutes apart, per bank support (2026-12-24); the spec
  guarantees neither. Support also said that the bank ignores `Retry-After`, stops sending
  when the token changes (not which token) and gives each attempt its own
  `X-Bank-Delivery-Id`;
- acquiring: a few more attempts. Its docs say "up to 3" on one page and "up to 3
  retries" on another and give no timing, so nothing in the SDK depends on the number.
  `MaxAge` (off by default) measures `modifiedDate`, when the invoice changed, so a
  delivery that arrives late fails it on every attempt. A stale event is therefore answered
  200 and reported, not refused; one without a date that can be read is handled, and
  reported too. The godoc recommends leaving `MaxAge` off.

## Background work

The SDK starts goroutines in four packages, at ten `go` statements.

- In `ratelimit.go`, `NewKeyedLimiter` starts `sweep` only for a positive `idleTTL`.
  It evicts idle, full buckets with no waiters until `KeyedLimiter.Stop` closes its
  stop channel. Stopping eviction leaves the limiter usable.
- In `internal/keycache`, `Cache.startLocked` starts `run` to coordinate a shared key
  fetch. It records the result or timeout, wakes the waiters and returns. Each waiter
  can leave independently, a request after 3 s. The fetch has its own deadline: 45 s, or
  for `Warm` the caller's when that is later.
- `Cache.run` calls the key provider in a separate goroutine. It can send a late
  result to a buffered channel and exit even after the coordinator has returned.
  The cache has no stop method. `run` ends when the fetch returns or its deadline
  passes; the provider goroutine ends only when the provider returns, so a
  provider that ignores its context can stay blocked indefinitely and nothing can
  stop it. The cache refuses new fetches while four such calls (`MaxHungFetches`)
  are still outstanding, so at most four of these goroutines pile up.
- In `webhook/relay`, `Relay.enqueue` starts one `run` worker per active target. It
  schedules deliveries and waits for retries, up to 600 s per wait. It exits on
  cancellation or when no attempts are in flight and the queue is empty or holds
  only retries due after the shutdown deadline; a nonempty queue held during a save
  otherwise keeps it alive. A target with nothing queued or in flight has no goroutines, so an
  idle relay has none of its own; the next delivery starts a worker again. Idle keep-alive
  connections of its HTTP client have `net/http` goroutines of their own until `Shutdown`
  closes them.
- `Relay.run` starts an `attempt` for each due delivery, up to four in flight per
  target. Each makes one POST with a 5 s timeout and exits after recording delivery,
  requeueing the job or reporting a drop.
- `targetDialer.race`, while a target registered over HTTP or adopted is being connected to,
  starts one goroutine per address tried. It returns only when all have ended: the first
  connection made cancels the others, and one made all the same is closed.
- `owner.begin` starts `read` for a read of the owner's client-info, at most one at a time
  and one a minute. It exits when `Options.Owner` returns; its context ends after 5 s, or
  when `Relay.Shutdown` cancels it. `Shutdown` waits for it last, and not past its own
  context, so a reader that ignores its context can outlive the relay; its answer then changes
  memory only. A panic of `Options.Owner` is recovered there and counts as a failed read, and
  so does `runtime.Goexit`.
- `Relay.Shutdown` starts a waiter that closes the completion channel and returns
  when all workers and attempts have finished.
- In `internal/undoc`, `publish` starts `deliver` for a report of undocumented API
  behaviour, only when the application set `Autoreport` or `OnReport`. It sends the report
  (at most 5 s) and calls `OnReport`, and exits. At most two run at a time and 20 start in an
  hour; a report that finds both places busy is dropped, there is no queue. `OnReport` is the
  application's code, so a callback that never returns keeps its goroutine and place. There is
  nothing to stop: a send in progress at exit is lost.
- In `internal/undoc`, `Sighting.Answered` starts a goroutine for a verified webhook delivery
  that shows undocumented behaviour. It builds the report, logs the warn and exits. One runs
  at a time. A logger that never returns keeps it, and then the receivers report nothing more.
- Besides the `go` statements, `accountCheck.store` in `webhook/relay` sets a
  `time.AfterFunc` for the client-info it keeps for an account token (only for
  `GET /personal/client-info`). The callback drops it from memory after 60 s.
  `Relay.Shutdown` stops the timers and waits for a callback in progress.
- A pull (`GET /relay/v1/events/next`) starts no goroutine: it waits on the one that
  serves its request, at most 25 s. `Relay.Shutdown` ends the wait but does not wait for
  the answer to be written; `http.Server.Shutdown` does.

Call `Relay.Shutdown(ctx)` before `http.Server.Shutdown`, which does not wait for relay
work, and `WaitForHandlers` of the handler after it. Give the relay one context with a
timeout and the other two another, 15 s longer than `EventTimeout`, and a container a grace
period longer than the sum of the two. The defaults are too short: Docker gives 10 s,
Kubernetes 30 s. The relay sets its stop flag under a lock that `Forward` holds for reading
from its stop check through its last enqueue; a full queue is reported to `OnError` after that
lock is released, so `Shutdown` does not wait for the callback. A delivery is either queued
before draining starts or refused with 503. If the shutdown context ends first, the relay
cancels in-flight attempts and still waits for the workers and attempts to exit. It closes idle
HTTP connections and counts unsent jobs as dropped. When `Shutdown` returns, no goroutine of
the relay is left (nor an idle connection of its HTTP client), except a read of client-info
whose reader ignores its context, and then only when the shutdown context has ended. Another
exception is a concurrent call: a second `Shutdown` whose own context ends while it waits for
the first returns at once with that error.

`OnError` runs on the goroutine that met the problem: the worker of a target (the queues and
mailbox events of its expired key), an `attempt` (a dropped job, a retry that overflows the
full queue, or, when it saves the target's health or removes a failing target, what that
change has to report: a state file directory that could not be synced, the queue of a removed
target, the queues and mailbox events of a key that is gone), `Forward` (a full
queue, events a mailbox dropped, client-info that could not be read, a failed `Record.Add`),
the goroutine serving a request to `APIHandler` (a failed key change or account-token check,
events a mailbox dropped, the queue of a removed or paused target), the caller of `IssueKey`,
`UpdateKey`, `RevokeKey` or `AdoptExisting` (a state file directory that could not be synced,
the queues and mailbox events of a key that is gone, the queue of a removed or paused
target), the
caller of `New` (a stored target the options no longer allow, a state file used without a lock; the
Relay is not returned yet),
or the caller of `Shutdown` (for what it dropped). A panic in it is recovered, but a callback
that blocks inside a worker or an `attempt` keeps that goroutine alive, so `Shutdown` keeps
waiting for it even after its context has ended; a callback there that itself waits for
`Shutdown` may never return. `Shutdown` makes its own reports while it holds the semaphore
that a second call waits for: a callback that blocks there holds it up, and one that calls
`Shutdown` again without a deadline never returns. A callback that runs
in `Forward`, in a request to `APIHandler` or in one of those methods does not hold up
`Shutdown`, and may still run after it has returned. Reports about the owner's client-info
and about an account-token check are collected and made after the lock of the owner's list
and the per-token check lock are released, so a callback that is slow, or that uses the
relay itself, does not hold up other events or checks. The per-event record lock is the
exception, by design: a full queue and a failed `Record.Add` are reported under it, a target's
late `Match` runs under it, and only a repeat of the same event waits for it (a
`webhook.Handler` also holds a repeat until `Forward` returns, unless its `NoDedup` is set).
That wait ends 3 s after the delivery arrived, or with its context, and the handler answers
it 503.

Reports of undocumented API behaviour keep process-wide state in `internal/undoc`,
because a warn is given once per process: the settings from `undocumented.Configure`
(an atomic pointer, replaced whole), the sets of reports already warned about, sent and
given to `OnReport` (each at most 1024, under one mutex that is never held around a log
call), the count of deliveries in the current hour, and a flag that stops detection after a
panic in report code or when a set is full.

A hook fills an `undoc.Answer` and calls `Values`, `Unparsed` or `Status`, and that is all it
does: the method runs inside `undoc.Guard`, builds the report if there is one, and gives it
to `undoc.Publish`. `Values` walks the decoded answer along a plan of its type that is built
once and leads only to registered enums, so an answer without enums costs one lookup. It
reports at most four unknown values at once, not counting those it passes over, looks at the
first 256 different ones, as monobank-rs does, and does not
report a blank string: an empty one is also what an absent field decodes to.

Building a report reads the whole body, so a repeated behaviour is passed over before that. The
process remembers, under a hash of the endpoint, action, options and field or value, which
report it built, at most 1024 of them. That set can fill before the set of warns, because one
warn covers several of its entries, such as the same value under two actions. From then on one
report a minute is built for all new behaviours together. When the set of warns is full,
detection stops for the process, with one last warn, and nothing is built any more. The process
builds a report again only if it could go now:
not while the hour is full or both slots are busy. A decoding error is remembered by the field
it names, and only if the report was about the same field. Reports for errors that do not
say where they are, or whose report was about another field, are built at most once a minute.

What an API's package knows of its answers (the registry of its models and how its errors look) is
an `undocopt.Package`, which `undocopt.Install` gives to its root client: `bank`, `personal`,
`corporate`, `business`, `acquiring` and `openbanking` do so. `installment` and `jar`, with
clients of their own, fill the `undocopt.Answer` themselves; neither has hooks or a logger, so the
warn goes to `Config.Logger`. `jar` has no published spec: only a 200 it cannot use counts. The
root client looks at the last attempt of a call, after the retries and the hooks: `Refused` at an
error answer, `Decoded` at a body it decoded itself. A package that decodes an answer, or needs a
field that did not come, puts an `undocopt.Answer` into the call's context (`Watch`) and calls
`Decoded` or `Missing` on it. `acquiring` reads every body itself, field by field, and gives
`Decoded` the result: its error is an `undoc.FieldError`, which names the field the call could not
use, so the report is about that one and not about an optional field that is odd too. An optional
field that `lenient.Into` left out is reported at the end of the call as an unknown value, with the
JSON type that came, and a statement row that was left out as an answer that does not decode.
A missing field gives one warn for each endpoint and field; the payload has no form for it, so
it is neither sent nor given to `OnReport`. A body that broke off or was not read to its end is
passed over. An answer with an `errCode`, an `errorCode` or an `errorDescription` is an error
before it is decoded, so nothing is reported of its fields. An error status whose body has one
of the codes of `relay/1` as its `errCode` (`internal/relaycode`; a test in `webhook/relay`
compares the list with the code and its documentation) is passed over when the application set
the base URL of a `personal` client: it comes from a relay, which documents it (decision of
2026-12-31). A relay serves no other API, so the other clients report such a code, and a
repeated `errCode` is not a relay's either. Four calls of `acquiring` have the `errCode` as
data beside the state; when such an answer cannot be used, the package passes it over itself.
No report changes the result of a call, its error, its retries or what the hooks, the debug log
and `otelmonobank` see; `client_calls_test.go` in `internal/undoc` compares them for every
method. A test in the package checks that every enum and decoder its response types reach is
described, and that the walk reaches every enum. `corporate.RenameCause` is no enum there: the
spec allows the operator's comment in it.

A key that the model lacks (`newfields.go`) breaks nothing, so it is looked for only when the
application asked for the reports, by `OnReport` or `Autoreport`. A look walks the whole body
along the registry's schema, five times as long as decoding it, so it is made at the first
successful answer of an endpoint and model, and then an hour after the last look at the earliest.
`looks` in the state has the times; of parallel answers one takes the look. Only at the end of a
call is it known that the answer was taken, so whoever puts an `undocopt.Answer` into the context
defers its `Done`: it looks unless the body did not decode, `Missing` was called, or `Drop`. The
name of the key may be data: the path ends in `?`, in the warn too, so two new fields of one type
in one object are one report. Known are the names of the schema, compared as `encoding/json` does,
those of `Registry.Unread` (in the spec, left out by the SDK on purpose), and `errCode` and
`errText` at the top. A hidden field is always shown as a string. Map keys and values of any form
are not looked at. `testdata/undocumented/answers.json` has every field that the specs give for an
answer, and a test checks each against the model that a call decodes it into; `endpoints.json` has
its hash. A receiver looks after its answer; the corporate one gives the body as it came and does
not look.

A webhook receiver fills an `undoc.Delivery`, only after it has verified the signature (in
`business` the access token and the signature), so a delivery the bank did not sign leaves
nothing in the state above. Its `Values`, `UnknownType` and `Unparsed` look at the event
before the application's function, which may change it, and give an `undoc.Sighting` or nil;
the headers and the body are copied only when something was seen. The report needs the status
of the answer, so `Serve` notes it and `Answered` builds the report and logs the warn on a
goroutine of its own: neither a large body nor a slow logger holds up the answer. What another
delivery shows while that goroutine works is dropped, and reported when it comes again. There
is no report when the application's function panics. Only a body that does not decode is
`unparsed`; one with a missing or empty field goes to `OnUnparsed` as before and is not
reported. The unsigned monoKEP callback and `webhook/relay` report nothing.

`held` in `sender.go` has every condition that keeps a report from being sent: a test binary, `go
run`, a debug build, an SDK version that is not a release, a base URL that the application set
(also the same one) or a changed HTTP client, a webhook receiver whose keys do not come from the
SDK's own client, a webhook of `business` or a callback of `installment` (the application gives
the secret that they are checked with), a part outside the shared vocabulary. The request goes
through an HTTP client of the package's own, which shares nothing with the application's or the
SDK's clients: no hooks, no cookies, no redirects, no kept connection. A payload never holds an
unknown value of an enum, only its length and character class, and for a sensitive enum
(`undoc.SensitiveEnum`: a gender, a kind of identity document) not even those. The fields `gender`
and `documentType` are always shown as a string, whatever came. The server only stores a report: a
job opens or updates the public issues once an hour, at most five new ones a day, and an issue
counts days, not reports. Any answer but a 2xx, such as the 503 of a full queue, is one Debug
record and no repeat. `monobanktest.CaptureReports` gives a test the reports without the limits
and without sending.

A report names an endpoint by the row of a generated table (`endpoints_gen.go`), never by
the path of the request. `scripts/check-undocumented.py` writes the table from the pinned
specs, with the statuses each lists for a route, and from the two lists that monobank-rs
owns and the report server checks reports against: the endpoints and webhooks, and the JSON
names. The copies are in `testdata/undocumented/shared/`. CI checks offline that the table is
what these files give and that its specs are the pinned ones, and a test calls every method
of every client and looks its requests up in the table. A weekly workflow compares the copies
with monobank-rs. An endpoint outside the shared list, of
which there is none today, would give the warn and never be sent.

## Staying true to the API

The SDK is written against monobank's published specs. Their hashes are pinned in
`testdata/spec-checksums.json` and a weekly workflow reports when one changes. Where the
docs are silent or wrong, the godoc says what is known and where it comes from, instead of
presenting a guess as a contract.

Unit tests run against fake servers. Tests against monobank itself are behind the
`integration` build tag.

## Modules

The root module is `.../go-monobank-sdk/v2` and follows SemVer. `otelmonobank` is a module
of its own, tagged `otelmonobank/vX.Y.Z`, so that users without OpenTelemetry do not get
its dependencies. `laravelmonobank` is a module of its own too, tagged
`laravelmonobank/v0.Y.Z` with `Y` the minor version of Laravel Go: it needs Go 1.27 and
the framework, which the root module must not. It is not in `go.work` (that would raise
the workspace to Go 1.27), and its `go.mod` replaces the root module with `../`, so it
builds against this checkout; a tag needs a released root version in its `require`.
`go.work` is for local development; CI tests each module with `GOWORK=off`.
