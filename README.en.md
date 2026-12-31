# go-monobank-sdk

[🇺🇦 Українська](README.md) · 🇬🇧 English

[![Go Reference](https://pkg.go.dev/badge/github.com/OlexiyOdarchuk/go-monobank-sdk/v2.svg)](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)
[![CI](https://github.com/OlexiyOdarchuk/go-monobank-sdk/actions/workflows/ci.yaml/badge.svg)](https://github.com/OlexiyOdarchuk/go-monobank-sdk/actions/workflows/ci.yaml)
[![codecov](https://codecov.io/gh/OlexiyOdarchuk/go-monobank-sdk/branch/main/graph/badge.svg)](https://codecov.io/gh/OlexiyOdarchuk/go-monobank-sdk)
[![Go Report Card](https://goreportcard.com/badge/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)](https://goreportcard.com/report/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)
[![MIT License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Full-featured Go SDK for every public monobank API: **personal**, **corporate**
(with monoКЕП digital signatures), **business** (corp-api for legal entities),
**acquiring** (with subscriptions / monopay-keys / split-receivers / T2P),
**installment** ("Покупка частинами") and **jar** (public jars). On top of
the API clients the SDK ships server-side helpers you would otherwise have
to write yourself — ECDSA signature verification, a drop-in `http.Handler`,
retry deduplication, HMAC-SHA256 for installment callbacks, typed enums for
MCC and currency codes, and a fake server for tests.

> Started as a fork of [vtopc/go-monobank](https://github.com/vtopc/go-monobank);
> grew because the upstream is intentionally a thin Open-API wrapper. Everything
> beyond that lives here.

## Installation

```bash
go get github.com/OlexiyOdarchuk/go-monobank-sdk/v2
```

Requires Go 1.26+ (`iter.Seq2` for paginators; the 1.26 floor is set by
`go 1.26.0` in `go.mod`).

## Use with AI

The [Go Agent Skill](skills/monobank/SKILL.md) covers money, rate limits and webhooks
with five offline tests. Download `monobank-skill.zip` from the
[GitHub release](https://github.com/OlexiyOdarchuk/go-monobank-sdk/releases) that matches
the SDK version in your project and unzip it in your project root.

```sh
mkdir -p .agents/skills && unzip -o monobank-skill.zip -d .agents/skills
```

For Claude Code replace both occurrences of `.agents` with `.claude`.
The archive holds one `monobank` directory, and unzipping overwrites matching files.
To update, save any local edits and replace the whole `monobank` directory.
The archive is attached only to releases that contain the skill, and no such release exists yet.
Until the next release the skill describes API that v2.3.0 does not have, so an application
on v2.3.0 should take the SDK from `main` too
(`go get github.com/OlexiyOdarchuk/go-monobank-sdk/v2@main`) or wait for the release.

To use the development version (`main`), run this in your project root.

```sh
mkdir -p .agents/skills && curl -fsSL https://github.com/OlexiyOdarchuk/go-monobank-sdk/archive/refs/heads/main.tar.gz | tar -xz -C .agents/skills --strip-components=2 go-monobank-sdk-main/skills/monobank
```

For Claude Code replace both occurrences of `.agents` with `.claude`.
The command overwrites matching files.

For tools that only read `AGENTS.md`, add these lines after installation.

```md
For monobank integrations in Go, read .agents/skills/monobank/SKILL.md.
Use the matching guide in .agents/skills/monobank/references/.
Check signatures against the installed SDK with go doc.
See https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2 and https://monobank.ishawyha.dev/go/ (currently the README).
Test offline with monobanktest and keep real credentials out of fixtures.
```

## API coverage

All six public monobank APIs. There is no official API for public jars
(monobank support, December 2026), so `jar` relies on the public jar page and
two community-documented endpoints. The internal mobile API has no public
spec — out of scope.

| API | Spec | Subpackage | Endpoints |
|---|---|---|---|
| Open API — personal (X-Token) | [api.monobank.ua/docs](https://api.monobank.ua/docs/) | `personal` | 6 + 2 in `bank` |
| Open API — corporate (ECDSA) + monoКЕП | [api-docs/providers](https://monobank.ua/api-docs/providers) | `corporate` | 17 |
| corp-api for legal entities | [corp-api.monobank.ua](https://corp-api.monobank.ua/) | `business` | 27 of 27 |
| Acquiring (`/api/merchant/*`) | [api-docs/acquiring](https://monobank.ua/api-docs/acquiring) | `acquiring` | 33 |
| Installment (HMAC-SHA256) | [api-docs/chast](https://monobank.ua/api-docs/chast) | `installment` | 16 |
| Open Banking (PSD2, mTLS) | [ob.mono.bank](https://ob.mono.bank/) | `openbanking` | 17 |
| JAR / public jars (community) | [community docs](https://github.com/andrew-demb/monobank-api-community-docs) | `jar` | 2 |

## Package layout

```
go-monobank-sdk/
├── (root)          base HTTP transport: Client, Option, retry, hooks
├── auth/           Authorizer + Personal/Corporate/Public + monoКЕП helpers
├── bank/           public endpoints (Rates, ServerKey) + shared types
│                   (ClientInfo, Account, Jar, Transaction) + Rates.Convert
├── personal/       Personal Open API (X-Token)
├── corporate/      Corporate Open API (ECDSA) + monoКЕП
├── business/       corp-api.monobank.ua — 27 of 27 endpoints
├── acquiring/      /api/merchant/* — 33 endpoints (invoices, QR, wallet,
│                   subscriptions, monopay-keys, split, T2P, POS) +
│                   ECDSA webhook verification
├── installment/    "Покупка частинами" (u2.monobank.com.ua) — 16 endpoints,
│                   HMAC-SHA256 body signing, VerifyCallback, CallbackHandler
├── openbanking/    Open Banking PSD2 (openbanking.mono.bank) — 17 endpoints:
│                   consents, accounts, payments; mTLS-only auth (QWAC)
├── jar/            public jars: /bank/jar/{id} + send.monobank.ua/api/handler
├── webhook/        Verify, Parse, http.Handler, Deduper for personal webhook
│   └── relay/      forwarding events to other programs (relay/1) + Filter
├── monobanktest/   fake monobank server + builders for testing
├── money/          typed Money + currency-aware arithmetic
├── currency/       ISO 4217 numeric code + alpha-3 name
├── mcc/            ISO 18245 enum + Category (Groceries, Fuel, Restaurants…)
├── otelmonobank/   (separate sub-module) OpenTelemetry integration
└── laravelmonobank/ (separate sub-module, Go 1.27) package for Laravel Go
```

Each subpackage imports independently — pull only what you need.

## Quick start: Personal API

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"
    "time"

    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

func main() {
    cli := personal.New(os.Getenv("MONO_TOKEN"))
    ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
    defer cancel()

    info, err := cli.ClientInfo(ctx)
    if err != nil {
        log.Fatal(err)
    }
    for _, a := range info.Accounts {
        fmt.Println(a.IBAN, a.Balance)
    }

    // Convenience lookups over the client-info graph: info.Account(id),
    // info.Accounts.ByIBAN(iban), info.Accounts.ByCurrency(currency.UAH),
    // info.Jar(id) — instead of looping the slices by hand.

    // A statement window > 31 days is paginated transparently.
    to := time.Now()
    from := to.Add(-90 * 24 * time.Hour)
    // A statement row names only the operation's currency. The SDK puts it
    // on Amount and Balance only when amount == operationAmount and is not
    // 0; otherwise Code is 0. A foreign operation whose amounts happen to
    // coincide gets the operation's currency, so take it from the account:
    acc := info.Accounts[0]
    for tx, err := range cli.TransactionsRangeIter(ctx, acc.AccountID, from, to) {
        if err != nil {
            log.Fatal(err)
        }
        tx.SetAccountCurrency(acc.Currency)
        fmt.Println(tx.Time, tx.Description, tx.Amount, tx.MCCCode().Category())
    }
}
```

Get a token at <https://api.monobank.ua/>.

### Personal card payments

Enable payments for the token in the [monobank dashboard](https://api.monobank.ua/).
All three calls return HTTP 403 without permission. Calling `CreatePayment`
sends a confirmation prompt to the client's app. This example requests
UAH 150. Supply a unique `orderID`, the recipient's `phone` and the payment `purpose`.

```go
created, err := cli.CreatePayment(ctx, personal.PaymentCreateRequest{
    ExternalID: orderID,
    Receiver:   personal.PaymentReceiver{Type: personal.PaymentReceiverPhone, Phone: phone},
    Amount:     money.New(15000, currency.UAH),
    Purpose:    purpose,
})
if err != nil {
    return err
}
status, err := cli.PaymentStatus(ctx, created.PaymentID)
if err != nil {
    return err
}
fmt.Println(status.Status)
```

To choose the UAH account to debit, set `PaymentCreateRequest.Account` to its
`AccountID` from `ClientInfo`. Otherwise the bank chooses the card. A sole proprietor
paying from a `fop` account must use `PaymentReceiverCard` with their own card
and provide a purpose of at least 6 characters.

The receiver and the purpose are checked before the request: `personal.ErrInvalidReceiver`
(details of one kind only; IBAN: UA and 27 digits; card: 13 to 19 digits with a valid check
digit; phone: `0XXXXXXXXX` or `380XXXXXXXXX`) and `personal.ErrInvalidPurpose` (3 to 420
characters).

If you omit `CallbackURL`, the bank sends the final payment status to
the token webhook if one is set. When using `webhook.Handler` for `StatementItem`
events, set `CallbackURL` to a separate HTTPS endpoint. The notification
body follows `personal.PaymentStatus`; the spec documents no signature for it. Before fulfilling an order, confirm
the status through `cli.PaymentStatus` with your saved payment ID.

Save `created.PaymentID`. While confirmation is pending, you can call
`cli.CancelPayment(ctx, created.PaymentID)`. Do not repeat a cancel after an error: read
`cli.PaymentStatus`. For `personal.PaymentPartiallyCompleted`, inspect
`status.Legs` for each card.

`CreatePayment` sends its request once, even with `WithUnsafeRetries`. After a
timeout, a 5xx or an answer that could not be read or has no `paymentId`, the payment may have been
created. Repeat the call with the same `ExternalID`: the bank refuses a repeated
`externalId` for 24 hours, so there will be no second payment. A 4xx answer to a
repeat refuses only the repeat: the first request may have created the payment, so do
not switch to a new `ExternalID` because of it.

Use `monobanktest.NewServer(t)` with `WithPaymentCreate`, `WithPaymentStatus`
and `WithPaymentCancel` to test without real payments. Each accepts a
`monobanktest.JSON(...)` or `monobanktest.Error(...)` response.

## Quick start: Webhook (receive events)

Webhook, callback, token and relay API handlers use `BodyTimeout` for the
whole body read. Zero is the default of 10 s, a negative value disables the
handler deadline, and a timeout returns 408; the receivers of the bank's
requests answer a body that broke off the same. Set the server's `ReadHeaderTimeout`
and `ReadTimeout`. The deadline from `ReadTimeout` is never extended only when
`ReadTimeout` is no longer than the handler limit. Otherwise the handler starts a
fresh deadline at the body read, and a deadline set by middleware is replaced.
Use a negative `BodyTimeout` to preserve an existing deadline unconditionally.
Only `ReadTimeout` bounds the body when a wrapper hides
`SetReadDeadline` without implementing `Unwrap() http.ResponseWriter`.

```go
package main

import (
    "context"
    "log"
    "net/http"
    "os"
    "regexp"

    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

func main() {
    keys := bank.New() // KeyProvider — fetches /bank/sync public key and caches it
    // The last segment of the webhook address: at least 32 letters, digits, "-"
    // or "_" that only you and the bank know: openssl rand -hex 32
    secret := os.Getenv("MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET")
    if !regexp.MustCompile(`^[A-Za-z0-9_-]{32,}$`).MatchString(secret) {
        log.Fatal("MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET must be at least 32 letters, digits, - or _")
    }

    h, err := webhook.NewHandler(context.Background(), webhook.Options{
        Keys: keys,
        OnEvent: func(_ context.Context, e *webhook.Response) error {
            // The transaction prints masked: no description, comment
            // or counterparty.
            log.Printf("transaction %v", e.Data.Transaction)
            return nil
        },
    })
    if err != nil {
        log.Fatal(err)
    }
    // NewHandler does no network I/O: the key would load on the first POST.
    // Warm (recommended) loads it now: the server does not start without
    // the bank, and the first delivery does not spend its 5 s on the key.
    if err := h.Warm(context.Background()); err != nil {
        log.Fatal(err)
    }

    http.Handle("/webhook/"+secret, h)
    log.Fatal(http.ListenAndServe(":8080", nil))
}
```

This short program stops at once on SIGTERM. In production let the events in
progress finish, as [`examples/webhook`](examples/webhook) does:

- on SIGTERM call `http.Server.Shutdown` and then the handler's
  `WaitForHandlers`, with one context for both that lasts 10 s longer than
  `EventTimeout` (30 s by default). `WaitForHandlers` waits for the events in
  progress: over HTTP/2 `Shutdown` does not wait for one whose connection the
  bank has closed. With a relay call `Relay.Shutdown` before both, with a
  timeout of its own;
- after the first signal call the `stop` of `signal.NotifyContext`, so that a
  second signal ends the process at once;
- set the container's grace period longer than the sum of both timeouts. The
  defaults are too short: Docker gives 10 s (`docker stop --timeout`,
  `stop_grace_period`), Kubernetes 30 s (`terminationGracePeriodSeconds`).

Subscribe a URL once: `personal.New(token).SetWebHook(ctx, "https://example.com/webhook/"+secret)`.
To switch the webhook off, call `DeleteWebHook(ctx)`; `SetWebHook` refuses an empty URL.

`webhook.Handler` automatically:
- loads the public key via `Keys.ServerKey` on the first POST that needs
  it (or in `Warm`) and refreshes it when `X-Key-Id` rotates; while the
  key is unavailable it answers 503,
- answers an empty POST (a body of zero bytes, which is how the bank checks
  a corporate webhook address) with 200 before the signature is checked, and
  calls nothing: not `OnEvent`, the deduper, the relay or `OnError`; a body of
  one space or `{}` is not empty and its signature is checked as usual,
- checks first that `X-Sign` is there and has the form of a signature, and
  only then reads the body: otherwise it answers 401, and an answer given
  before the body is read closes the connection (the corporate, acquiring, business and
  installment handlers do the same with their headers),
- verifies the ECDSA signature in `X-Sign`,
- parses the payload into a typed `Response`,
- when `Accounts` is set, passes only events on those accounts and jars to
  `OnEvent`; the rest get 200 and go to `OnOtherAccount`,
- gives a signed event the SDK cannot parse (a field of another type, or a
  body that is not JSON), or one without an id, a time, an amount or a
  currency, to `OnUnparsed` raw, with the reason and a ready link to report
  it; without `OnUnparsed` it answers 200 and passes the reason and the link
  to `OnError` (read the report before you submit it); set at least one of
  the two, or such an event leaves no trace,
- skips repeated deliveries so monobank retries don't run your callback twice:
  by default in the memory of this process (100,000 events); in production set
  `Dedup`, `DedupContext`, `DedupClaim` or `DedupToken` to a store that lasts,
- runs `OnEvent` on a context that is not cancelled when the bank hangs up
  after 5 s, bounded by `EventTimeout` (30 s by default), so a database write
  finishes and is recorded by the deduper,
- returns 200/401/405/408/413/500/503 according to the result.

A valid signature means the event comes from monobank, not that it is meant for
your server. So give the bank an address that cannot be guessed: one with a
random segment in the path, as in the example above. Keep it private (also out
of access logs), and if it leaks, set a new one with `SetWebHook`.

To have the handler pass only the accounts you need, list them in
`Options.Accounts`. Take the ids from client-info, but add those it does not
list: events also arrive for a card somebody shared with you and for auxiliary jars.

### A charity event: a ticket for a donation

If an event should trigger something, check what that depends on. A ticket to a
charity event for a donation of 500 UAH or more depends on the jar, the amount
and the comment:

```go
OnEvent: func(ctx context.Context, e *webhook.Response) error {
    t := e.Data.Transaction
    // jarID is the id of the fundraiser's UAH jar; the amount is in kopiykas.
    if e.Data.AccountID != jarID || t.Amount.Minor < 500_00 {
        return nil // not a donation for a ticket
    }
    // The comment holds the guest's code. IssueTicket issues once per t.ID
    // and remembers it in a database: the same event can arrive twice.
    return tickets.IssueTicket(ctx, t.ID, t.Comment)
},
```

So that a guest does not type the amount and the code by hand, `jar.PayLink` builds
the link that opens the jar with the amount and the comment (the guest's code)
already filled in:

```go
// shortID is the id of the jar's share link, send.monobank.ua/jar/<shortID>.
link, err := jar.PayLink(shortID, money.New(500_00, currency.UAH), code)
// https://send.monobank.ua/jar/<shortID>?a=500&t=%6B%37%71…
```

The bank does not document the `a` and `t` parameters, and the page can change.
It lowercases the address, so the comment is written byte by byte as `%XX`: capitals
in it survive. The page ignores an amount outside the jar's limits (10 to 29 999 UAH
on the jars checked) and `PayLink` does not check this, because each jar has its own
limits. A guest can edit both fields: confirm a donation by the jar's event, not by
the link.

> A jar is for fundraising. Taking payment for goods or services on a jar is not
> an official way to accept payments, and accepting payments is regulated by the
> National Bank of Ukraine. Don't do it; if you do, it's on your conscience. To
> sell, use [acquiring](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring).

## Quick start: Corporate API (ECDSA)

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"

    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
)

func main() {
    privPEM, err := os.ReadFile("mono-corp.key")
    if err != nil {
        log.Fatal(err)
    }
    maker, err := auth.NewCorpAuthMaker(privPEM)
    if err != nil {
        log.Fatal(err)
    }
    cli, err := corporate.New(maker)
    if err != nil {
        log.Fatal(err)
    }

    ctx := context.Background()
    tok, err := cli.Auth(ctx, "https://yourapp/cb", auth.PermSt, auth.PermPI)
    if err != nil {
        log.Fatal(err)
    }
    // → redirect the user to tok.AcceptURL,
    //   then poll cli.CheckAuth(ctx, tok.RequestID).
    fmt.Println("Show the customer this link:", tok.AcceptURL)
}
```

`cli.Grants(ctx, 0, "")` returns the first page of active company grants.
While `page.NextCursor != nil`, fetch the next page with
`cli.Grants(ctx, 0, *page.NextCursor)`. The bank allows 10 requests per minute per key.
Every HTTP request counts, the SDK's automatic retries included. To read all pages use
`for grant, err := range cli.GrantsIter(ctx)`, which waits as needed to keep to the limit.
Only a `nil` `ExpiresAt` means no expiry. One that is not `nil` but `IsZero()` means that the
end is not known: `ExpiresAtText` holds the text that could not be read, or is empty when the
bank did not send the field.
`ErrGrantsUnreadable` says that a row was left out; the other grants are read, and `GrantsIter` goes on.
Save the full `RequestID` during authorization. The mask in the list cannot be
used with `RevokeGrant`.

For a grant with `auth.PermMonoID`, call `cli.MonoID(ctx, requestID)`.
The bank approves this permission separately. For a grant without it the method
returns `corporate.ErrNoMonoIDData`. `MonoIDInfo` masks its fields in
`fmt` and `slog`. Keep the JSON out of logs because it contains personal data.

The `corporate` subpackage also covers monoКЕП — digital document signatures
in the mobile app: `cli.SignatureCreate / SignatureStatus / SignatureCancel`.
`IsSigned` repeats what the bank says and is false if a listed signer has no `tin` or no
`signature`; the SDK does not verify the signature itself.

`cli.Rename` requests a new company name and `cli.RenameCancel` cancels the request. An
answer that does not show an open (or, for the second, a canceled) request is an error, with
the result beside it. If its text says that the change may have been requested or canceled,
look at `RenameRequest` of `cli.GetSettings`. Read `RenameRequest.Status` of `cli.Rename`
without an error too: `approved` and a status the SDK does not know are no errors, and the
latter may be a refusal.

`corporate.NewBankRequestHandler` receives the events of the corporate webhook: it
checks the signature and gives the raw body to `OnRequest`. By default it skips a
repeated event by `statementItem.id`, in the memory of the process, and answers it
200; for a store that lasts set `Dedup`, `DedupContext` or `DedupClaim`, and `NoDedup`
turns deduplication off.

For `CallbackURL` mount `corporate.NewSignatureCallbackHandler` on a separate path
with a random segment. The spec (v261113) does not mention a signature; monobank
staff said in the developer chat on 2026-12-14 that the callback carries no
`X-Key-Id` or `X-Sign`. The handler passes on only the unverified `requestId` and
does not merge repeats or parallel calls. Ignore IDs you did not get from
`SignatureCreate`; for your own, read the state with `SignatureStatus` before
acting. A callback may never arrive, so also poll the state while the request is
valid (72 hours).

## Quick start: Business API (legal entities)

```go
import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"

cli := business.New(os.Getenv("MONO_BUSINESS_TOKEN"))
accs, err := cli.Accounts(ctx)
if err != nil { return err }

key, err := business.NewIdempotencyKey() // UUID v4
if err != nil { return err }
out, err := cli.PreparePayment(ctx, key, &business.PaymentRequest{...})
if err != nil { return err }
```

`PreparePayment`, `CreateSalaryRegistry` and `SubmitSalaryRegistryBatch` take an
`Idempotency-Key` — generate one with `business.NewIdempotencyKey()` once per
payment, registry or batch, not per attempt. Retries with the same
key are guaranteed safe — the bank returns the same response without
duplicating the operation. An empty key is refused locally with
`ErrIdempotencyKeyRequired`, because the bank treats a missing header as
"no dedupe" and would happily create a duplicate.
For the salary registry calls (`CreateSalaryRegistry`, `SubmitSalaryRegistryBatch`)
the key must be a UUID, and so must the `id` of `SalaryRegistryStatus` and a
non-empty `RegistryID` of `SearchSalaryRegistryRecipients`: any other value is
refused locally (`ErrInvalidRequest`) and no request is sent. So are an account that
has not the form of an IBAN (29 characters for `UA`), a tax number that is not 10
digits, control characters, and a receiver's code and name that are swapped.
`AdditionalInfo` is an exception: its pattern in the spec allows control characters
other than a line break, so they are sent as they are.

### Payment webhooks

The bank sends events about the company's payments to the address you
registered with `Client.SaveWebhook`. `business.NewWebhookHandler` receives and
verifies them:

```go
// The token endpoint: the bank sends Login and TokenSecret here and gets an
// access token for 10 minutes. Both are the same texts you gave to SaveWebhook.
tokens, err := business.NewTokenHandler(business.TokenHandlerOptions{
    Credentials: []business.TokenCredentials{{
        Login:       os.Getenv("MONO_BUSINESS_WEBHOOK_LOGIN"),
        TokenSecret: os.Getenv("MONO_BUSINESS_TOKEN_SECRET"), // at least 32 bytes
    }},
    OnError: func(err error) { log.Printf("business token: %v", err) },
})
if err != nil {
    log.Fatal(err)
}

// storage stands for your own store: the SDK has none.
h, err := business.NewWebhookHandler(business.WebhookHandlerOptions{
    // The same SigningSecret you gave to SaveWebhook.
    SigningSecrets: []string{os.Getenv("MONO_BUSINESS_SIGNING_SECRET")},
    // The tokens in force that the token endpoint issued.
    Tokens: tokens.Tokens,
    // The bank waits 15 s for the response and does not repeat an event after
    // a 200: put the work in a queue or a database and return nil once the
    // event is safe.
    OnEvent: func(ctx context.Context, e *business.WebhookEvent) error {
        // The amount arrives as a decimal in hryvnias, and Type tells the
        // direction. AmountMoney gives kopiykas.
        amount, err := e.Payment.AmountMoney()
        if err != nil {
            // A repeated delivery fails the same way: store the event for a
            // person to look at.
            log.Printf("payment %q (%s): amount: %v", e.Payment.ID, e.Type, err)
            return storage.SaveEvent(ctx, e)
        }
        // Log only what is needed: the event also holds the counterparty's
        // name and IBAN.
        log.Printf("payment %q: %s, %s", e.Payment.ID, e.Type, amount)
        return nil
    },
    // A signed event this SDK cannot read. Store u.Body: the bank does not
    // repeat it after a 200. u.Message() has the reason and a link to an issue
    // in the SDK's repository with u.Report() filled in; nothing is sent
    // automatically.
    OnUnparsed: func(ctx context.Context, u *business.UnparsedWebhook) error {
        log.Print(u.Message())
        return storage.Save(ctx, u.DedupKey(), u.Body)
    },
    OnError: func(err error) { log.Printf("business webhook: %v", err) },
})
if err != nil {
    log.Fatal(err)
}
http.Handle("/webhooks/monobank-business/token", tokens)
http.Handle("/webhooks/monobank-business", h)
```

The order is this: the bank calls the token endpoint (`TokenURL`) while
`SaveWebhook` runs and may deliver events right after it. So first start both
handlers, and only then call `SaveWebhook`. Both addresses must be `https` and
must not redirect: the bank does not follow redirects. Set `ReadHeaderTimeout`
and `ReadTimeout` on the `http.Server`.

Tokens are not stored but computed from `TokenSecret` and the current minute,
so an issued token is accepted after a restart and by other instances with the
same secret. Keep the clocks of the instances synchronised. To replace the
secret:

1. Add the new pair to `Credentials` beside the old one in every instance. If
   the signing secret changes too, add the new one to `SigningSecrets` beside
   the old one.
2. Wait until no delivery waits for a repeat: for 30 minutes after that rollout
   no instance was down, and every delivery was answered within 15 s and not
   with a 3xx, 408, 429 or 5xx. Then call `SaveWebhook` with the new values. If
   the signing secret stays, pass the current one.
3. If `SaveWebhook` returned an error, keep the old values and call it again:
   the old settings may still be in force. After it succeeds, wait at least 30
   minutes more, then remove the old pair and the old signing secret from every
   instance.
4. Compare the statement with the payments received since before the change: an
   event the bank gave up on is only there.

Keeping the old pair does not extend a token that was already issued: it is
refused after at most 12 minutes, and a repeat answered 401 does not come again.
The old pair stays because the bank may still ask for a token with it.

The 30 minutes are a margin, not a number from the bank: five attempts (bank
support) 4–5 minutes apart take 16–20 minutes, and the specification guarantees
neither number. The docs do not say whether a repeat carries a new token, so
step 2 matters. For a leaked secret do not wait in either step: call
`SaveWebhook` as soon as every instance has the new values, remove the old ones
as soon as it succeeds, and rely on the statement.

If you have your own token endpoint, give `Tokens` a function that
returns every token it issued that has not expired; it runs for every delivery.

The amount: in the statement `amount` is an integer in kopiykas with a sign,
while in the webhook it is a decimal in hryvnias (`1500.00` is 1500 UAH), and
the direction of the payment is told by `WebhookEvent.Type`, not by a sign.
Use `WebhookPayment.AmountMoney()` to calculate with it. Count money as
received only when `Type` is `payment.incoming`, `Payment.Status` is `DONE`
and `Payment.Reverse` is `false`.

Delivery is at least once, so `OnEvent` has to be safe to run twice.
Deduplication is on by default and lives in the memory of the process (up to
100,000 keys): it is empty after a restart and is not shared between instances.
For production set `Dedup`, `DedupContext` or `DedupClaim` to a store that
lasts. With several instances use `DedupClaim`: with the other two, two
instances can still process one event at the same time.

Per bank support (2026-12-24), the bank makes up to five attempts four
minutes apart, ignores `Retry-After` and stops sending when the token
changes; support did not say which token. Each attempt has its own
`X-Bank-Delivery-Id`. A transfer between accounts of one company produces
two events. The answer about `reverse` was ambiguous, so handle reversals
separately. Only one signature version is in use. Support said a new one
would be announced in advance and advised avoiding newlines in the payment
purpose. Length units and whether an empty purpose is accepted remain
unclear.

The bank delivers an event again only after a timeout, a connection error, a
3xx, 408, 429 or 5xx; any other 4xx is final: the event does not come again
and has to be found in the statement. The specification guarantees neither the
interval nor the number of attempts. An error from `OnEvent` is answered 500,
so the bank repeats the delivery. For tests without the bank,
`monobanktest.NewBusinessWebhookSigner` signs a request the way the bank does,
and `monobanktest.BusinessTokenRequest` builds a request to the token
endpoint. A runnable program is
[`examples/business-webhook`](examples/business-webhook); it also shows how to
stop the server on SIGTERM. Set the container's grace period longer than its
40 s: the defaults of Docker (10 s) and Kubernetes (30 s) are too short.

## Quick start: Acquiring

```go
import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"

cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))

inv, err := cli.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{
    Amount:   10000,           // minor units → 100.00 UAH
    Currency: currency.UAH,    // or just 980
    MerchantPaymInfo: &acquiring.MerchantPaymInfo{
        Reference:   "order-42-1", // new for every payment attempt
        Destination: "Order #42",
    },
    Validity:    600,
    PaymentType: acquiring.PaymentDebit,
    SuccessURL:  "https://shop.example/pay/ok",   // separate success/failure return
    FailURL:     "https://shop.example/pay/fail", // URLs (redirect is enabled by
                                                  // monobank support on request)
    WithAppURL:  true,                            // ← also ask for an in-app deep link
})
if err != nil { return err }
// → hand inv.PageURL (web) or inv.AppURL (monobank app) to the customer; track
//   status via webhook or InvoiceStatus. Redirect is an unreliable payment
//   signal — treat webHookUrl as the source of truth.
```

```go
// Verify acquiring webhook (ECDSA-SHA256, ASN.1 DER).
// /api/merchant/pubkey returns base64(PEM(SPKI)).
keyResp, err := cli.PubKey(ctx)
if err != nil {
    http.Error(w, "key unavailable", 500)
    return
}
pub, err := keyResp.Public() // or acquiring.ParsePubKey([]byte(keyResp.Key))
if err != nil {
    http.Error(w, "bad key", 500)
    return
}
if err := acquiring.VerifyWebhook(pub, body, r.Header.Get("X-Sign")); err != nil {
    http.Error(w, "bad signature", 400)
    return
}

// Mono may deliver the same body more than once. Dedup persistently on
// the invoiceId and the SHA-256 of the verified body (a redelivery
// repeats the body byte for byte), and order states by modifiedDate.
// Before you take an order for paid, compare event.InvoiceID with the one
// your CreateInvoice returned, and event.Amount and event.Currency with those
// of the order: an equal reference is not enough.
// acquiring.DedupKey(event) is for code that has only the parsed state.
event, err := acquiring.ParseWebhook(body)
if err != nil {
    http.Error(w, "bad body", 400)
    return
}
sum := sha256.Sum256(body) // crypto/sha256, encoding/hex
dedupKey := event.InvoiceID + "|" + hex.EncodeToString(sum[:])
// VerifyWebhookFresh adds an age check on modifiedDate; better leave it
// off: modifiedDate is when the invoice changed, not when it was sent.
```

Payments and refunds with an unknown outcome:

The client sends the calls that charge, refund, capture, create or close an
invoice once, whatever the retry options. Only a retry layer of your own (a
`RoundTripper`, `WithHTTPDoer`, a proxy) can repeat one. If you have such a
layer, any error after sending means unknown, and neither a 4xx, a `failure`
answer nor a `failure` entry closes an attempt: go to rule 4.

1. **One open attempt.** Before a new charge for an order, every earlier
   invoice whose ID you know must be closed: `failure`, `expired`, `reversed`
   with the whole amount returned (add up the `success` entries of
   `CancelList`), or invalidated with `RemoveInvoice` and then not
   `processing`, `hold` or `success`. One in `created` can still be paid. The
   docs do not say this about `failure`, so call `RemoveInvoice` for it too if
   the buyer has its page, then check the status again.
2. **A lost response** (no answer, 408, 5xx) means unknown, not failed:
   `monobank.MayHaveBeenDone(err)` is `true`.
   The exception is `monobank.NotSent(err)` being `true`: the request certainly
   did not reach the bank, and the attempt is closed. Give every attempt a new
   `Reference`, stored with the order before sending. Look at all rows with that `Reference` in `Statement`, from before the first
   attempt until now, with the `code` the invoice was created with; for a QR
   cash desk read `QRDetails` first, or a payment made between the two reads
   shows in neither. `success` proves a payment if the row has the amount and
   the currency of the attempt too, and its invoice ID when you know it. `hold` and `processing` are
   followed by invoice ID, `failure` closes the attempt only if its `Reference`
   was sent once. Nothing found, or a failed read, is still unknown: do not
   charge again, look later, then rule 4.
3. **Refunds.** Give every attempt of a refund its own new `ExtRef`, stored
   before sending together with your own ID of that refund. Look up all its
   attempts in `CancelList` of `InvoiceStatus`. A `success` entry for any of
   them: the refund is done, send nothing more for it. `processing`: wait. Send
   a new attempt only when every earlier one has failed: by its own answer
   (status `failure`, or a 4xx other than 408), or by a `failure` entry
   with its `ExtRef`, if that `ExtRef` was sent once. The bank documents no
   deduplication by `ExtRef`. An attempt in `processing`, or one that none of
   this explains, blocks every new refund of that invoice, partial ones
   included: look later; if it stays unknown, rule 4.
4. **Way out.** A person checks an attempt that stays unknown in the merchant
   cabinet or with the bank's support. Record the answer: the attempt then
   counts as done or failed. Exception: after a lost `CreateInvoice` without
   `QrID` you can create a new invoice, since the buyer never got the lost
   `PageURL`. This does not apply to `PaymentDirect`, `WalletPayment` or
   `SyncPayment`: they charge at once.

The same caution applies to `SubscriptionEdit` with `RefundAmount > 0`: after a
lost response the outcome is unknown. `SubscriptionStatus` shows whether it is
cancelled, but not whether the refund was made. Do not refund again until the
bank confirms the outcome.

A 200 without a field or a list the call needs, or about another invoice,
subscription or key than the one asked for, is an error too, and `errors.Is` finds
`monobank.ErrEmptyResponse` in it. For a write (an invoice, a charge, a refund)
it says that the operation may have been done: that is a lost response, and the
same rules apply. So it does for an answer that broke off in the middle or says of an
error (see below). `Statement`, `SubscriptionList`, `SubscriptionPayments` and `Wallet`
leave out a row without a field it needs (ID, status, amount, currency) and return
the other rows together with the error; so does `InvoiceStatus` with the refund history. Such an
answer is not complete.

A 200 with an `errCode`, an `errorCode` or an `errorDescription` is an error in every package, also
with data beside it: `acquiring.Code(err)` gives the `errCode`, and if the id of what was made is there too, the result comes with the error. The
exceptions are `InvoiceStatus`, `SyncPayment`, `PaymentDirect` and `WalletPayment`, where the
`errCode` of the answer tells why a payment failed. For a charge, a refund or another write the outcome is still unknown after it, and
the rules above apply: it does not allow a new attempt.

Before you decide that an order is paid or unpaid:

- **Statement.** No status shows a refund: refunds are only in the row's
  `CancelList`, so check it before you ship.
- **QR cash desk.** An invoice is yours if `InvoiceStatus` shows your
  `Reference`, amount and currency; do not reset the amount of another one. The docs do not say that
  `QRResetAmount` makes an invoice unpayable, so close it too (rule 1). After
  `ORDER_IN_PROGRESS` create no other invoice, follow that `InvoiceID`.
- **3-D Secure.** In the response of `PaymentDirect` and `WalletPayment`
  check `Status` first: `success` and `failure` are final. Send the buyer to
  `TDSUrl` only when `Status` is `processing` and `TDSUrl` is not empty;
  otherwise, while the status is not final, call `PollInvoice`. The docs do
  not say whether `TDSUrl` can come with a final status.
- **`SyncPayment`.** The request has no `webHookUrl`, so do not wait for a
  webhook: read `Status` in the response, and while it is not final, call
  `PollInvoice`. Only `success` is a payment. `PollInvoice` stops at `hold`
  only with `TreatHoldAsTerminal`.
- **Subscriptions.** If the list of charges is empty, first try an earlier
  `DateFrom`. Then pass `""` as the charge status to `ClassifyChargeWithPaid`:
  with `Summary.TotalPaid` of 1 or more the result is `HealthUnknown`, which
  does not revoke access, or `HealthWalletDead`. `TotalPaid` counts every
  charge ever made, so it does not show that the current period is paid.
  After a cancellation count the paid period from the latest successful
  charge. The docs do not state the order of charges and a page holds 20 by
  default, so read every page with `SubscriptionPaymentsAll` and compare
  `ChargedAt`. If you refunded that charge, its period is no longer paid.

Covered scenarios: one-shot debit, auth-then-capture (hold +
`FinalizeInvoice` and the amount; a partial capture with `FinalizeInvoicePartial`),
recurrent payments via tokenized cards, scheduled subscriptions
(`SubscriptionCreate/Edit/Remove/Status/List/Payments`), QR cashboxes,
refunds (full with `CancelInvoice`, partial with `CancelInvoicePartial`;
both `*Partial` methods return `ErrInvalidAmount` for an amount of 0 and
send nothing), fiscal receipts, statement export for reconciliation, direct PAN
flows (for merchants in PCI DSS scope), monopay button
(`MonoPayKeyImport/Delete/List`, order signing with `SignMonoPayOrder`),
split payments (`SplitReceivers`),
T2P terminals (`Terminals`, `T2PPaymentStatus`), POS transaction
refunds (`POSTransactionCancelWithResponse`, `POSTransactionCancelStatus`).

## Quick start: Installment ("Покупка частинами")

```go
import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"

cli, err := installment.New(
    os.Getenv("CHAST_STORE_ID"),
    os.Getenv("CHAST_SECRET"),
    installment.WithBaseURL(installment.BaseURLSandbox),
)
if err != nil { return err } // ErrEmptyStoreID / ErrEmptySecret / ErrInvalidBaseURL / …

order, err := cli.CreateOrder(ctx, &installment.CreateOrderRequest{
    StoreOrderID: "ORD-001",
    ClientPhone:  "+380501234561",                // ...1 = sandbox success
    TotalSum:     installment.NewMoney(2499, 99), // 2499.99 UAH (typed Money)
    Invoice: installment.CreateOrderInvoice{
        Number: "INV-001", Date: "2026-05-13",
        Source: installment.SourceInternet,
    },
    AvailablePrograms: []installment.Program{{AvailablePartsCount: []int{3, 6}}},
    Products: []installment.Product{
        {Name: "Kit", Count: 1, Sum: installment.NewMoney(2499, 99)},
    },
    ResultCallback: "https://shop/api/chast/cb",
})
if err != nil { return err }
// → poll cli.OrderState(ctx, order.OrderID) until WAITING_FOR_STORE_CONFIRM
// → ship the goods → cli.ConfirmOrder(ctx, order.OrderID)
```

When `Program.Type` is empty, `CreateOrder` sends `"type":"payment_installments"`
without changing the request you passed in. It preserves any nonempty value.
The spec marks the field as unused. The default is sent for compatibility.

Body signing is automatic (HMAC-SHA256 with your store secret). For
incoming bank callbacks: `cli.VerifyCallback(body, signatureHeader)`.
Wrong-length signature → `ErrCallbackBadLength`; wrong MAC →
`ErrCallbackSignatureMismatch` — separate sentinels for security
telemetry. Parse the callback body with `installment.ParseCallback(body)`
→ `*OrderStateInfo`. `info.State.IsTerminal()` reports whether the state is
final, and `info.IsPaid()` whether the sale went through: `SUCCESS` with `ACTIVE`
or `DONE`. `SUCCESS` alone is not enough: a returned order has it too
(`SUCCESS/RETURNED`).

For the `result_callback` address there is a ready `http.Handler`,
`installment.NewCallbackHandler`: it caps the body, verifies the signature
over the raw body, parses the callback and passes it to `OnEvent` (an error →
500, otherwise 200). Callbacks of one `order_id` run one at a time, and
`OnEvent`'s `ctx` is not cancelled when the bank hangs up (bounded by
`EventTimeout`, 30 s). Deduplication is on by default, in the memory of this
process; for a store that lasts set `Dedup`, `DedupContext` or `DedupClaim`, as
in acquiring, and `NoDedup` turns it off. The key is
`order_id|state|order_sub_state` (`installment.DedupKey`). A repeated callback
gets 200 without `OnEvent`; an `OnEvent` error releases the key and answers
500, because a key left recorded after a failure would answer the repeated
callback 200 without handling it. A panic in `OnEvent` releases the key too,
then propagates as a panic of the handler (`net/http` aborts the connection
without an answer). Without a deduper that lasts, record that key in the same
transaction as the work, or delete it when the work fails. The deduper is not a
protection against a replayed request: the signature covers no time, and an
in-memory deduper forgets its keys on restart and its oldest key once it holds
more than its capacity (100,000 by default), so a repeated callback can run
`OnEvent` again.
Take a callback as a hint: read the state with `OrderState`, on
`WAITING_FOR_STORE_CONFIRM` hand over the goods (once per `order_id`), then
call `ConfirmOrder`, as the spec's flow has it. The goods of a QR cart are handed
over at `SUCCESS/ACTIVE`, without `ConfirmOrder`. If `ConfirmOrder` fails, check
the order with `OrderState` again. Check an order whose callback did not
arrive with `OrderState` too.

```go
h, err := installment.NewCallbackHandler(installment.CallbackHandlerOptions{
    Client:  cli,
    OnEvent: func(ctx context.Context, info *installment.OrderStateInfo) error {
        return orders.QueueCheck(ctx, info.OrderID) // your queue
    },
    // Dedup, DedupContext or DedupClaim: a store that lasts; the default is process memory
})
if err != nil { return err }
http.Handle("POST /api/chast/cb", h)
```

Every money field in installment (`TotalSum`, `Sum`, `Reverse.Sum`,
`Commission`, `CreditAmount`, …) is `installment.Money` — int64 kopecks
inside, exact-decimal MarshalJSON/UnmarshalJSON (string-based parsing,
no float64 in the hot path). `0.10`/`0.20`/`0.30` round-trip exactly.

## Quick start: Jar

```go
import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"

cli, err := jar.New()
if err != nil { return err }

// 1) If you know the longJarId (from the widget URL; a placeholder here) — straight to /bank/jar/{id}:
info, err := cli.ByLongID(ctx, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
if err != nil { return err }
fmt.Println(info.Title, info.Money(), "/", info.GoalMoney())

// 2) If you only have a share link:
id, err := jar.ParseShareLink("https://send.monobank.ua/jar/AAAAAAAAAA")
if err != nil { return err }
short, err := cli.ByShortID(ctx, id)
if err != nil { return err }
// → cache short.LongJarID and use ByLongID for repeated polls
```

Both endpoints are unauthenticated and read-only. `send.monobank.ua` has
tighter rate limits — cache `LongJarID` and only call `ByLongID` for
recurring updates.

`ByLongID` returns an error when the answer has no `jarId`, `amount` or
`currency`. `ByShortID` returns one when the id in the answer is blank. An answer without a balance is returned:
`HasJarAmount` is then `false` and `JarAmount` is 0.

`ByLongID` and `ByShortID` repeat the request after a 429, a 5xx (but 501 and 505) or a network
failure by themselves: 3 attempts including the first, a base pause of 500 ms, at most 30 s, honoring
`Retry-After`, like the other clients of the SDK. `ByShortID` is a `POST`; the
bank does not document it, and the SDK treats it as a read, so it may be sent
more than once.
Bound the call with a context deadline. `jar.WithRetry(attempts, base, max)`
changes the numbers, `jar.WithRetry(1, 0, 0)` turns retries off.

> A jar is for fundraising. Taking payment for goods or services on a jar is not
> an official way to accept payments, and accepting payments is regulated by the
> National Bank of Ukraine. Don't do it; if you do, it's on your conscience. To
> sell, use [acquiring](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring).

## Features

### Base client ([root])

- `monobank.New(opts...)` — `*http.Client`, `HTTPDoer`, base URL, retry,
  auth, slog logger, request/response hooks, client-side rate limiter.
- The built-in `*http.Client` has a 60 s timeout per attempt, up to 10 s of
  them to connect; the same goes for `installment`, `jar` and
  `openbanking.NewMTLSHTTPClient`. Your own
  client passed with `WithHTTPClient` keeps its timeout; to change only
  the timeout: `monobank.WithHTTPClient(&http.Client{Timeout: d})`.
- `WithBaseURL(uri)` — the path of `uri` is put in front of every
  request path (`https://proxy.example/mono` →
  `.../mono/personal/client-info`), for a reverse proxy that routes by
  the prefix and removes it. The `corporate` signature covers the path
  without the prefix. For the APIs themselves pass scheme and host only.
  A URL without a scheme or a host, or with a login, a query, a fragment or a
  port outside 1–65535, gives `ErrInvalidURL` from the first request.
- `WithMaxResponseSize(n)` — the largest response body (64 MiB by
  default); a longer one gives `ErrResponseTooLarge`. `APIError.Body`
  keeps the first 64 KiB of an error body. An empty body where JSON is
  expected gives `ErrEmptyResponse` (204 and endpoints without a
  response body are unchanged).
- Requests that are safe to repeat are retried by default on 429 and 5xx (but 501 and 505, which a repeat does not help): 3 attempts
  including the first, an exponential pause with jitter from 500 ms, at most 30
  s, honoring `Retry-After`. `WithRetry(attempts, base, max)` changes the
  numbers, `WithRetry(1, 0, 0)` turns retries off (for example, when your own
  `*http.Client` already retries). After a network failure, an answer that
  breaks off included, only reads and requests with an `Idempotency-Key` are
  repeated, and if there was no answer at all also the deletes of `business` and
  `RevokeConsent` and `CancelPayment` of `openbanking`; if no connection could
  be made, nothing was sent, so any request is. For writes the last part holds
  only with the standard transport (`*http.Transport`): another one, a wrapper
  included, may not report its connections. If the outcome of a write is unknown
  (its answer was lost or cannot be used, a 408, a 5xx), the error says that the
  operation may have been done, and `monobank.MayHaveBeenDone(err)` is `true`:
  check the state before you repeat it.
  `installment` has its own client and `installment.WithRetry` with the same
  numbers: it repeats only the calls that read and sends those that create or
  change something once; `jar` retries `ByLongID` and `ByShortID` itself, see
  the Jar section.
- `WithRateLimiter(RateLimiter)` — client-side throttle (see "Rate limits"
  below).
- `WithStatementPacing(d)` — pause between the requests of `personal`
  range statements (60 s by default, `0` turns it off).
- `acquiring.WithCMS(name, version)` — `X-Cms` / `X-Cms-Version` headers
  for CMS plugins.
- `WithUnsafeRetries(bool)` — by default POST/PATCH retries are gated on
  the `Idempotency-Key` header (a load-balancer 502 may arrive after the
  upstream already processed the request, so a blind retry would create
  a duplicate). The option turns retries on for the other POST/PATCH calls
  (webhook addresses or contacts, for example), except those whose godoc says
  they are sent once. Calls that move money or create
  something that can be paid (invoices, refunds, payments, subscriptions), and
  Open Banking consents, are sent once with it too. The read-only
  `business.SearchSalaryRegistryRecipients`, `personal.PaymentStatus`,
  `corporate.RegistrationStatus` and
  `openbanking.TestCertificateStatus` are the exceptions: they are retried
  without `WithUnsafeRetries`.
- `APIError` — typed error with method, URL, received/expected status,
  parsed `ErrorDescription` and `ErrorCode` (sent by corp-api as `errorCode`,
  by acquiring and a relay as `errCode`), `TraceID` and the raw body. Implements
  `errors.Is` against the package sentinels (see below). Its text has the
  status, the method, the route template, the code and the description, and
  neither the body nor the values in the path.
- `WithRequestHook` / `WithResponseHook` — plug in metrics or tracing
  without replacing the transport. These options overwrite each other —
  to ADD a hook on top of an existing one (e.g. application hook +
  OpenTelemetry): `Client.ChainRequestHook(fn)` / `ChainResponseHook(fn)`.
  For a full middleware chain use `WithRoundTripper(http.RoundTripper)`:
  a clean slot for OpenTelemetry / Datadog / circuit-breaker that
  preserves the inner `*http.Client`'s timeout and cookie jar.
- `WithUserAgentPrefix(string)` — puts your application's part in front
  of the SDK part of the User-Agent:
  `monobank.WithUserAgentPrefix("acme/1.2.3")` gives
  `acme/1.2.3 go-monobank-sdk/vX.Y.Z (linux; goX.Y.Z)`. Mono uses it in
  support to disambiguate your service from other SDK users. `jar` and
  `installment` have the same option. Only visible ASCII and spaces
  inside are allowed (spaces and tabs around the value are dropped). An
  empty value, or one with any other character, is refused: every call returns
  `monobank.ErrInvalidUserAgent` and sends nothing (in `jar` and
  `installment`, `New` returns the error). Keep secrets and personal data
  out of it: the bank sees the value.
- `WithUserAgent(string)` — replaces the whole User-Agent;
  `monobank.UserAgent()` gives the SDK part for a value of your own. An
  empty or whitespace-only value is ignored; with a line break or another
  ASCII control character but a tab in it, every call returns
  `monobank.ErrInvalidUserAgent`.
- `Client.Close() error` — implements `io.Closer`; stops the
  background sweeper of a `KeyedLimiter`. Safe to call on a client
  without a limiter.

### Insecure base URL

By default, `WithBaseURL("http://...")` for a non-loopback host
returns `monobank.ErrInsecureBaseURL` from the first `Do` — a
config mistake should not silently send the X-Token in the clear.
Loopback is always allowed — both `localhost` in any case and any IP for which
`net.IP.IsLoopback` is true (`127.0.0.0/8`, `::1`). Opt in
explicitly for MITM-proxy debugging or VPN-internal staging:

```go
cli := personal.New(token,
    monobank.WithInsecureBaseURL(true),
    monobank.WithBaseURL("http://staging.example.com"),
)
// Option order does NOT matter — New does a two-pass apply.
```

The same guard lives in `installment.New`, `jar.New`, and
`corporate.Client.Auth` (for the `X-Callback URL`; the callback is
optional — without it, poll `CheckAuth`, where pending is a 401
"X-Request-Id unauthorized", see `corporate.IsAuthPending` and
`corporate.AuthReasonOf`), and for `ResultCallback` in `installment`. Each package has
its own `WithInsecureBaseURL` / `AllowInsecureCallback` / `WithInsecureResultCallback` for opt-out.

### Masking tokens and personal data

Types that hold a token, a key or personal data implement
`slog.LogValuer` and `fmt.Formatter` with the same mask:

```go
slog.Info("auth", "creds", auth.NewPersonal(token))
// → ... creds=auth.Personal{token:***}
fmt.Printf("%+v\n", account) // {id:*** … iban:UA***6001 cardMasks:[****1234] …}
```

What is covered:

- **Secrets.** `auth.Personal`, `auth.CorpAuthMaker`,
  `business.TokenAuth`, `business.WebhookHandlerOptions` (the signing
  secrets), `business.TokenCredentials`, `business.TokenHandlerOptions`,
  `acquiring.TokenAuth`, `installment.Client` (a value and a pointer),
  `openbanking.MTLSConfig`: in slog and in `fmt` with any verb (`%v`,
  `%+v`, `%#v`, `%s`…). `json.Marshal` gives `{"Token":"***"}` for both
  `TokenAuth` types, masks both fields of `business.TokenCredentials` and
  leaves `KeyPEM` out of `MTLSConfig`. Clients
  (a `monobank.Client` with any authorizer from `monobank.WithAuth`,
  and the `personal`, `business`, `acquiring`, `corporate` and
  `installment` clients) do not show the token or key when printed
  either.
- **Personal and card data.** Types with `LogValue` in `bank`,
  `business`, `acquiring`, `openbanking`, `installment`, `corporate`,
  `jar` and `webhook`: an IBAN keeps its country code and last 4, a card
  number its last 4, a name its first letter and `***` (its length does
  not show); tax and company numbers, document numbers, `clientId`, the
  ids of accounts and jars in `bank`, CVV, expiry dates and card tokens
  become `***`; `sendId` and receipt ids are not shown; free text
  (purposes, comments), the salary and `leClientID` in `business`, and in
  `jar` also the jar's title, the owner's name and the images, are reduced
  to whether they are set. An IBAN of up to 8 characters, a card mask of
  up to 6, or a value with a non-ASCII character is hidden in full. The
  counterparty's name in `bank.Transaction` and `business.WebhookPayment`,
  and both IBANs in the latter, become `***`. `acquiring` masks requests, responses, basket
  lines, statement rows, the merchant, employees, submerchants and split
  receivers: names, IBANs and card masks (`maskedPan`) become `***` in
  full, the order's texts (`reference`, `destination`, `comment`,
  `extRef`), the names of goods and files are reduced to whether they are
  set, emails and `metadata` to their number; payment ids, amounts,
  statuses and currencies stay readable. `installment`, `openbanking` and
  `corporate` mask requests and responses alike: phones and emails are
  hidden in full, the names of goods, of the store and of the merchant are
  reduced to whether they are set, lists of goods and `sendIds` to their
  number; of a consent id in `openbanking` only the last 4 characters are
  shown, and nothing of one shorter than 9. A webhook event (`webhook.Response`,
  `acquiring.InvoiceStatusResponse`) and responses such as
  `bank.ClientInfo` are masked as a whole. The full list is the types
  with a `LogValue` method in the godoc.
- In `fmt` and slog, the clients in `jar`, `personal`, `corporate`,
  `business`, `acquiring`, `openbanking` and `bank`, and `monobank.Client`
  show only their type and masked base addresses. `acquiring` also shows the mode.
  Tokens, keys and the User-Agent are hidden.
- **Addresses.** In the same types a URL keeps its scheme, host and port,
  one of an app's own scheme only the scheme (`myapp://***`), and without
  `//` after the colon (`myapp:done`), or with an invisible or control
  character or invalid UTF-8 in the host, it is `***`. Of the links of
  `openbanking` (`_links`) only their presence is shown. Links to a
  payment, QR, 3-D Secure or receipt page in `acquiring` are treated the
  same way. Where the address itself is
  a secret, only whether it is set is shown.

What the mask does not do:

- A typed nil pointer to a response or a client, passed to slog directly,
  gives the text of a panic ("LogValue panicked") with a stack instead of
  `<nil>`: `LogValue` has a value receiver. Check the pointer for nil
  before logging it: on error, log just the error or pass
  `fmt.Sprint(response)` for the text `<nil>`. Pass a non-nil pointer
  directly to keep the structured fields.
- `json.Marshal` of a DTO is not masked: JSON is the wire format. So
  `slog.NewJSONHandler` masks a value passed to slog directly, but not a
  DTO in a struct of your own, a slice or a map, such as the slice a
  client method returns (`Statement`, `Wallet` in `acquiring`). Pass the
  DTO itself to slog, and log the elements one by one or only their
  number.
- `fmt` does not call methods on unexported fields, so a DTO in an
  unexported field of your struct prints as is. The SDK stores tokens
  and keys so that they do not show there either. Likewise, an SDK client
  in an unexported field does not show its token or key, but its base
  address and User-Agent may print as is.
- A pointer to a plain slice, a map or a struct of your own with a DTO
  (`*[]installment.Product`) inside a struct, a slice or a map prints
  unmasked with `%s` and `%q`: the verb does not fit a pointer, and `fmt`
  does not call the methods of the elements. Use `%v`, or a named list type
  of the SDK (`bank.Accounts`, `business.Contacts`,
  `openbanking.AccountList`), which masks itself.
- `fmt` handles `%p`, and `%w` with a value that is not an error, by
  itself, without calling `Format`, so the mask does not apply. This is
  the same for every type of the SDK.
- Masking covers `fmt` and slog. Tools that read fields through
  reflection and bypass methods (dumpers such as `go-spew`, debuggers)
  see the values as they are.
- `GODEBUG=http2debug=1` or `2` makes `net/http` write the headers of every
  HTTP/2 request to the log, the token included, past the masking of the SDK. Use it
  only for local debugging with a test token.
- A field you log explicitly (`slog.String("iban", acc.IBAN)`) is not
  masked.

### Rate limits

Mono throttles most endpoints — for example, `/personal/client-info` and
`/personal/statement/{account}/…` allow a call "не частіше ніж 1 раз у
60 секунд" (at most once per 60 seconds). monobank support (December
2026) said the statement limit counts per token, not per account. Past
the limit the server returns `429`; a `Retry-After` header is not documented
for the personal API, but if one arrives the retry honors it. A wait longer
than `maxDelay` (30 s by default) is not slept: the retries stop, the
error comes back at once, and the wait is in `APIError.RetryAfter`.
Without the header each sleep is capped at `maxDelay` too, so a retry
alone will not wait out 60 seconds: the two default retries come within
about 1.5 s. corp-api sends
`X-Rate-Limit-Retry-After-Seconds`; it is honored the same way.

`personal.Client.TransactionsRange` / `TransactionsRangeIter` pause
between their own requests (`WithStatementPacing`, 60 s by default);
separate calls and clients are not coordinated.

> Under sustained abuse Mono's edge (AWS) may return `403` with an HTML
> body (not a JSON `errorDescription`) and block the IP for roughly a
> day — distinct from a token-permission `403`. The `ErrForbidden`
> sentinel still matches on status, and `APIError.IsEdgeBlock()` is true.
> Don't retry that `403` aggressively.
> (Undocumented officially; described by the
> [community docs](https://github.com/andrew-demb/monobank-api-community-docs).)

To avoid hitting `429` from the start, add `WithRateLimiter`:

```go
import (
    "time"

    monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

lim := monobank.NewLimiter(time.Minute, 1) // 1 request / 60s
cli := personal.New(token,
    monobank.WithRateLimiter(lim),
)
```

`Wait` runs before every attempt, including a retry after a `429` or
`5xx`, so each attempt takes one token from the limiter.
`RateLimiter.Wait(ctx)` matches the signature of
`*golang.org/x/time/rate.Limiter` — drop yours in if you need finer
controls. Waiting calls are served in the order they came, and a wait that
would outlast the context's deadline fails at once. Retries wait for the
limiter too: if the bank keeps answering
503, a call with this example takes about 2 minutes, up to 3 if the token
was just spent, so set a context deadline.

The statement limit counts per token, so use one `Limiter` per token for all
its statement calls, whatever the account. `KeyedLimiter` creates one bucket
per key. Without an explicit key the personal client sets a route default:
one bucket for all statements of a client, one per payment route, while
`ClientInfo` and the other calls share the empty key. The accounts, balances and
statement calls of `openbanking` use the consent id. An explicit
`monobank.WithLimiterKey` wins over the route default, so one `KeyedLimiter`
used for several tokens needs an explicit key per token. With a positive
`idleTTL`, buckets idle for longer are evicted by a background sweeper so
the map stays bounded under churn (pass `idleTTL <= 0` to disable eviction;
long-running services should always pass a sensible TTL, e.g. ~10× the
`every` interval). A bucket is removed only once it is full again and nobody
waits on it, so eviction never lets a request skip the limit.

### Structured errors

The personal, corporate and business APIs return errors as
`{"errorDescription": "..."}`, acquiring as `{"errCode": "...", "errText": "..."}`.
The description (`errorDescription`, `errText` or `message`) is in
`APIError.ErrorDescription`:

```go
_, err := cli.ClientInfo(ctx)

// Sentinel errors for common control flow:
switch {
case errors.Is(err, monobank.ErrUnauthorized):    // 401
    log.Println("invalid token")
case errors.Is(err, monobank.ErrForbidden):       // 403
    log.Println("token lacks endpoint permission")
case errors.Is(err, monobank.ErrNotFound):        // 404
    log.Println("entity not found")
case errors.Is(err, monobank.ErrTooManyRequests): // 429
    log.Println("rate limit exceeded")
}

// Full APIError when you need ErrorDescription / raw body:
var apiErr *monobank.APIError
if errors.As(err, &apiErr) {
    log.Printf("HTTP %d: %s", apiErr.StatusCode, apiErr.ErrorDescription)
}
```

`monobank.NotSent(err)` says that the request certainly did not reach the bank: the
SDK refused it, or no connection was made. `false` means "sent, or not known".

`monobank.MayHaveBeenDone(err)` is the counterpart: the call changes something, and the bank may
have carried it out despite the error (a lost answer, a time-out, a 408, a 5xx, an answer that
cannot be used). It is `true` also when the last answer is a plain 400 and the answer to an earlier
attempt was lost. Look for the payment first, then decide whether to repeat. It is `false` for reads
and refusals, and never `true` together with `NotSent`. Ask it of the error the method returned, not
of an `*APIError` taken out with `errors.As`, nor of a copy of its text.

A row of a list that cannot be read is a `*monobank.RowError` with its number, and the other
rows come. An iterator goes on after it, so `continue` reads the rest. When an entry of a list inside a
single object cannot be read, such as a refund in `acquiring.InvoiceStatus`, the error comes beside the
object but is no `RowError`: the object is not whole.

```go
var row *monobank.RowError
if errors.As(err, &row) {
    log.Print(err) // the list is not complete
    continue
}
```

`apiErr.IsEdgeBlock()` tells a block of your address at the bank's edge (a 403 with a page)
from a refusal of the API, and `apiErr.IsVPNBlocked()` a refusal because of a VPN or a proxy.
Quote `apiErr.TraceID` to the bank's support.

Open Banking returns a list of messages. The code and the text of the first are in
`ErrorCode` and `ErrorDescription` and in the text of the error; `openbanking.Messages(err)`
gives them all. When the bank accepted a create (201) and the answer is incomplete, the error
is `*openbanking.AcceptedError`: do not repeat the call, what could be read is in the result
returned with it. Check for it first, before `context.DeadlineExceeded` and other reasons to
try again: such a reason may be inside it.

`installment` has its own format and its own `installment.APIError` with
`Message`, `TraceID`, `RetryAfter` and `Route` fields. Callback failures expose two sentinels:
`installment.ErrCallbackBadLength` (wrong-length header) and
`installment.ErrCallbackSignatureMismatch` (wrong MAC) — separate so
security telemetry can tell "malformed" from "forgery attempt".

Other useful sentinel errors:

- `monobank.{ErrEmptyRequest, ErrInvalidURL, ErrInsecureBaseURL, ErrEmptyResponse, ErrResponseTooLarge, ErrInvalidUserAgent}`
- `auth.{ErrEmptyToken, ErrInvalidToken}` — an X-Token that is empty, starts or ends with a space, or has a character a header cannot carry is refused before the first request.
- `business.{ErrIdempotencyKeyRequired, ErrInvalidRequest, ErrInvalidTimeRange, ErrInvalidWebhook, ErrInvalidWebhookHandler, ErrNilRequest, ErrUnknownCurrency, ErrWebhookBadSignature, ErrWebhookHeader, ErrWebhookStale, ErrWebhookToken, ErrWebhookVersion}`
- `installment.{ErrBelowMinimum, ErrEmptyOrderID, ErrEmptyStoreReturnID, ErrEmptyDate, ErrInvalidDate, ErrEmptyPhone, ErrInvalidPhone, ErrEmptyQRID, ErrInvalidStoreOrderID, ErrEmptyResultCallback, ErrInvalidResultCallback, ErrInvalidInvoice, ErrInvalidPrograms, ErrEmptyProducts, ErrInvalidProductName, ErrInvalidProductCount, ErrInvalidEDRPOUCode, ErrEmptyStoreID, ErrInvalidStoreID, ErrEmptySecret, ErrInsecureBaseURL, ErrInvalidBaseURL, ErrInvalidUserAgent}`
- `acquiring.{ErrEmptyID, ErrInvalidPaymentType, ErrSaveCardRequired, ErrEmptyRedirectURL, ErrDestinationTooLong, ErrCommentTooLong, ErrTooManyMetadata, ErrInvalidDiscount, ErrInvalidRequest, ErrInvalidMonoPayKey, ErrInvalidMonoPayPayload, ErrInvalidMonoPayRequestID, ErrBadSignature, ErrWebhookStale, ErrWebhookNoTimestamp}`
- `personal.{ErrEmptyID, ErrInsecureWebHook, ErrInvalidWebHook}`
- `corporate.{ErrInsecureCallback, ErrInvalidCallback, ErrInsecureWebHook, ErrInvalidWebHook, ErrInvalidRegistration, ErrInvalidCompanyName, ErrInvalidCompanyUpdate, ErrInvalidPermissions, ErrInvalidSendID, ErrInvalidSignatureRequest, ErrPublicKeyMismatch, ErrNoPublicKey, ErrLogoTooLarge, ErrLogoWrongType, ErrEmptyAuthMaker, ErrEmptyID, ErrNilRequest}`
- `openbanking.{ErrEmptyID, ErrInvalidCA, ErrInvalidRequest, ErrMissingBookingStatus, ErrMissingConsentID, ErrMissingPSUIPAddress, ErrNilRequest, ErrNoClientCert, ErrOutcomeUnknown, ErrRepeatedPage, ErrUnreadablePageLink, ErrUnreadableRow}`
- `jar.{ErrNotFound, ErrRateLimited, ErrEmptyJarID, ErrEmptyClientID, ErrInvalidClientID, ErrInsecureBaseURL, ErrInvalidBaseURL, ErrInvalidUserAgent, ErrInvalidPayLink, ErrInvalidShareLink}`
- `money.ErrOverflow` — int64 overflow in `Add/Sub/Mul`.

The SDK refuses empty or blank IDs in the path, the query or the body before sending.
Use `errors.Is` with `ErrEmptyID` in `acquiring`, `personal`, `corporate` and
`openbanking`, `business.ErrInvalidRequest` (`business.ErrOperationRefRequired` for
`Operation`), `jar.ErrEmptyJarID` or `jar.ErrEmptyClientID`.

A whitespace-only `Consent-ID` gives `openbanking.ErrMissingConsentID`. The invoice date on a
guarantee letter is optional. An invalid date (expected `YYYY-MM-DD`) gives
`installment.ErrInvalidInvoice`.

### `bank` — public endpoints

- `Rates(ctx)` — current bank rates.
- `Rates.Convert(amount Money, to Code)` — converts an amount at the
  bank's rate for the pair, in either direction. Without one it converts
  through UAH: an estimate, not a rate of the bank. If there is no rate for
  that either, it returns `bank.ErrNoRate`.
- `Rates.Pair(a, b Code)` — the row with the price of `a` in `b`.
- `ServerKey(ctx)` — public ECDSA key for webhook verification; cached
  and auto-refreshed inside `webhook.Handler`.

### `webhook` — server side

- `Verify(pub, body, signatureB64)` — accepts both raw `r||s` and ASN.1 DER.
- `Parse(body)` → `*Response` with typed fields (transaction, mcc,
  amount, balance, opAmount, currencyCode, hold, etc.).
- `NewHandler(ctx, Options)` — drop-in `http.Handler`: verification,
  parsing, dedup, key auto-refresh. The constructor does no network I/O:
  the key is loaded on the first POST that needs it.
- `Handler.Warm(ctx)` — load the key now and get an error if the bank is
  unreachable (`NewHandler`, then `Warm`). Recommended at startup: besides
  failing early, it keeps the key fetch out of the first delivery's 5 s.
  Bounded by `ctx`'s deadline, or 10 s without one.
- Deduplication is on by default: without `Dedup`, `DedupContext` and
  `DedupClaim` the handler uses its own `MemoryDeduper` of 100,000 events (about 13 to 25 MB when
  full). It lives in one process: a restart empties it and other processes do not see
  it. `Options.NoDedup` turns deduplication off; together with a deduper it
  is `ErrDedupConflict`.
- `Options.DedupContext` (`ContextDeduper`) — dedup for stores that take
  a context and can fail (Redis, SQL). A `Has` error → 503 without
  calling `OnEvent`; an `Add` error after `OnEvent` succeeded → 200 and
  `OnError`. Mono retries after 60 s and 600 s and then disables the
  webhook, so a store outage of about 11 minutes or more can switch it
  off. Bank support confirmed (2026-12-30) that after three failed
  deliveries it has to be registered again, with `SetWebHook`, to receive
  later transactions. Cannot be combined with `Dedup` (`ErrDedupConflict`).
- `NewMemoryDeduper(n)` — LRU set keyed on `Data.Transaction.ID` (the
  transaction id inside the payload). Swap in your own `Deduper` for
  Redis/SQL — the in-memory variant loses state on restart, which makes
  replay of a previously-valid webhook possible. The zero value of
  `MemoryDeduper` is ready to use too (capacity 100,000); once more keys are
  recorded than its capacity, the least recently used one is forgotten, and a redelivery
  with that key runs `OnEvent` again. When a key used less than 11 minutes
  ago is forgotten, `OnError` gets an error: raise the capacity.
- `Options.MaxBodyBytes` — request-body cap (default 1 MiB via
  `DefaultMaxBodyBytes`). Protects a publicly-exposed webhook URL from
  OOM by a hostile POST.
- ServerKey fetches are shared by concurrent requests and throttled: the next
  one starts no sooner than 30 s after a successful one and 5 s after a failed
  one. A delivery waits for it until 3 s after it arrived and then gets 503,
  while the fetch goes on (up to 45 s), so the next delivery has the key. The
  client's limiter (`WithRateLimiter`) does not hold these fetches back; a
  direct `ServerKey` or `PubKey` call waits for it.
- Unless deduplication is off, concurrent deliveries of the same transaction
  run one after another within the process, so `OnEvent` does not run twice.
  The second waits until 3 s after it arrived (the wait for the key included)
  and then gets 503. For several replicas use `DedupClaim` (`ClaimDeduper`) or
  `DedupToken` (`TokenDeduper`, the same with a token by which the store knows
  its own lease): an atomic `Claim` in the shared store, then `Complete` or
  `Release`; a delivery held by another replica gets 503. The store's lease
  must be longer than `EventTimeout` plus 4 s (plus 8 s with a relay) and
  shorter than 60 s. Each call of the store gets 2 s (with a relay's `Record`
  there is also a limit together, see `EventTimeout`): when `Has` or `Claim`
  takes longer, the answer is 503. An `OnEvent` error releases the key and
  answers 500; a panic releases it too and then goes on as a panic of the
  handler (`net/http` aborts the response: the connection on HTTP/1.x, the
  stream on HTTP/2).
- `Options.Accounts` — ids of accounts and jars; `nil` passes every
  event, an empty list or an empty id is `ErrInvalidAccounts`. Events on
  other accounts get 200 without the deduper or `OnEvent` and go to
  `OnOtherAccount`; one that `Parse` refuses goes to `OnError` with
  `ErrUnparsedOtherAccount` instead.
- `Options.OnPayment` receives the final state of a payment made with
  `personal.Client.CreatePayment` without a `callbackUrl`: the spec says the
  bank sends it to the token's webhook. The spec does not say whether that
  request is signed; without a valid signature the answer is 401, as for
  everything else. An error of the function → 500 and another delivery.
- `Options.OnUnparsed` receives a signed event that `Parse` refuses (one with
  a key repeated in its object at any depth too), or one
  without `id`, `time`, `amount` or `currencyCode` (with `Accounts`, also
  without an account) (`*webhook.Unparsed`): the raw `Body` and the
  `Reason`, which names the field path and the JSON types, never a value
  from the body. `nil` → 200, an error → 500 and Mono delivers the event again. Without `OnUnparsed`
  such an event gets 200 and `OnError` gets an error wrapping
  `ErrUnparsed` whose text is `Unparsed.Message()`: the reason and a link
  to a new issue in the SDK's repository with the report filled in
  (`Unparsed.Report()`: the SDK version, the platform and Go version, the
  kind `unparsed`, the place `webhook:statement`, the reason, the body with
  JSON types in place of values; only keys the SDK knows and a known `type`
  are kept). Nothing is sent by itself. The link opens the repository's
  "Undocumented API behaviour" form (shared with monobank-rs) with its
  fields filled in; if it cannot be opened, paste the parts of
  `Unparsed.Report()` into the same fields by hand. Read the report before you submit it. The deduper sees such an
  event under `sha256:<hex SHA-256 of the body>`. With `Accounts`, an event
  whose account can be read from the body (`data.account`, as the relay
  reads it) and is not listed gets 200 without `OnUnparsed`, and `OnError`
  gets an error wrapping `ErrUnparsedOtherAccount`; an event whose account
  cannot be read goes to `OnUnparsed`. An event of a type the SDK does not
  know goes to `OnUnknownEvent`, whatever the shape of its `data`, once per
  body: an error → 500 and another delivery. The older `OnUnknownType` returns
  no error; set at most one of them. Without either the answer is 200 and
  `OnError` gets `ErrUnknownType`.
- `Options.EventTimeout` (30 s by default) bounds `OnEvent`. Its context keeps
  the request's values but is not cancelled with it. The time before `OnEvent`
  is not part of it: up to 3 s after the delivery arrived for the waits, and
  the time for the stores, which are the deduper's check and a relay's
  `Record`: up to 2 s a call, and together until 4 s after the arrival or 2 s
  for all calls, whichever ends later. The check of the `Record` has at least
  0.5 s, and recording an event that the relay has queued 1 s. The handler
  answers after `OnEvent`. When stopping, call `http.Server.Shutdown`, then
  `WaitForHandlers`, and give them 10 s more than `EventTimeout`. Every webhook
  and callback handler has `WaitForHandlers`.
- A signature that fails while `X-Key-Id` differs from the cached key is
  answered 401 only after the key was fetched after the request arrived.
  While that is not possible (30 s after any key fetch, including right
  after `Warm`, or while the key provider fails) the answer is 503 and
  Mono retries. Every rejected POST is reported to `OnError`, without
  the body.
- `Options.MaxEventAge` — an event older than this (by
  `statementItem.time`) gets 200 and goes nowhere (`ErrEventTooOld` in
  `OnError`). Off by default; 24 h with `Options.Relay`.

### `webhook/relay` — forwarding events to other programs

monobank keeps one webhook per token, and one account often has several
programs. `relay.New` forwards every verified event to URLs set in code,
each with its own filter (protocol `relay/1`, shared with monobank-rs):

```go
r, err := relay.New(relay.Options{
    Owner: personal.New(token), // only events of the owner's accounts and jars
    Targets: []relay.Target{
        {URL: "https://budget.example/mono/<secret>", Filter: relay.Filter{Direction: relay.Credit}},
        {URL: "http://tickets:8080/hook", AllowInsecure: true}, // a charity event ticket for a donation
    },
})
if err != nil { return err }
h, err := webhook.NewHandler(ctx, webhook.Options{Keys: bank.New(), OnEvent: onEvent, Relay: r})
if err != nil { return err }
// When stopping, before http.Server.Shutdown:
if err := r.Shutdown(ctxWithDeadline); err != nil { log.Print(err) }
// Then srv.Shutdown and h.WaitForHandlers with one timeout of their own. The
// container's grace period has to be longer than the sum of both; the defaults of Docker (10 s) and
// Kubernetes (30 s) are too short.
```

- A target gets the bank's request unchanged: the body byte for byte,
  `X-Sign` and `X-Key-Id`. Any receiver that checks the bank's signature
  works as a target unchanged; it takes the bank's key from
  `api.monobank.ua`, never from the relay. The relay also sends
  `Content-Type`, `X-Mono-Relay-Hops` and `User-Agent`, and the HTTP
  library adds its own (`Host`, `Content-Length` and the like); a target
  must not depend on whether those are there.
- The bank's answer does not wait for targets. Retries 60 and 600 s after
  a network error, a timeout (5 s), 408, 429 or 5xx; up to 4 deliveries
  at once and 1024 queued per target; no redirects, no proxies from the
  environment. The queue is in memory.
- Only events of the owner's accounts and jars (from client-info through
  `Owner`, at most once a minute) and of the ids in `Accounts` are
  forwarded; `AnyAccount` forwards all. An event of a known account is
  forwarded however late it is. When it cannot be told whose account it is
  (client-info could not be read, 3 s have passed, or the last read was less
  than a minute ago), the event gets 200 but is not forwarded, the bank will
  not repeat it, and `OnError` gets a report. To miss nothing, list the
  owner's ids in `Accounts`. Give `Owner` a
  client of its own, without a rate limiter shared with your program.
- The bank's redelivery after a failed `OnEvent` is not forwarded again
  (a record in memory and, optionally, in `Options.Record`).
  `X-Mono-Relay-Hops` keeps relays from looping (at most 4). An event not
  passed on because of the counter is passed on when it comes again with a
  smaller one, once, without another `OnEvent` (the last 10,000 are remembered,
  in memory). Connect applications to one relay directly, not through a chain
  of relays.
- `Shutdown(ctx)` stops accepting (503, the bank retries later) and waits
  for the queue until `ctx`'s deadline. Other parts of the SDK start
  goroutines too; the full list is in the "Background work" section of
  [`ARCHITECTURE.md`](ARCHITECTURE.md#background-work).
- Targets see the personal data of the events their filter lets through:
  tell whoever runs them.

#### Registering applications with the relay

For a charity event, put the jar ID in `Options.Accounts`. Enable
`Options.API` with the bank handler's `IngressURL` and a dedicated
`StateFile` for keys and URLs. Limit the ticket desk to credits to that jar.

```go
desk, err := r.IssueKey(ctx, relay.KeyRequest{
    Name: "tickets", Scope: relay.Filter{Accounts: []string{jarID}, Direction: relay.Credit},
})
```

Share `desk.Key.Reveal()` privately. Serve `r.APIHandler()` at the root
of its own HTTPS host. The [ticket desk example](examples/relay-charity)
uses that host and key with `personal.New`. Fetch the signature verification
key directly from the bank.

`SetWebHook` checks an HTTPS URL by GET (exactly 200 within 5 seconds).
`ClientInfo` returns the first URL and `DeleteWebHook(ctx)` clears the key's
slots. A key defaults to one slot. Use `/relay/v1/targets` to list, filter,
pause or delete targets. Both the key scope and the target filter apply.
A failed attempt after 24 hours of continuous failures removes a registered
target, if at least three events could not be delivered to it in that time. The state file holds the targets' full URLs: keep it as a secret.

One process at a time works with a state file: `relay.New` locks the file
`<StateFile>.lock` beside it, waits up to 30 seconds for the previous process
to end, and then returns `relay.ErrStateFileInUse`. In a deployment, stop the
old process first (in Kubernetes, the `Recreate` strategy): if it is stopped
only once the new one is ready, the new one does not start. The old process's
`Shutdown` has to fit into these 30 seconds. Keep the file on a local disk.
Its directory has to exist: without it `relay.New` returns an error. Give
every process the same path: a state file reached through a symbolic or a
hard link counts as another file for the lock.

Once the ingress is live, `r.AdoptExisting(ctx, bankClient)` registers
the previous webhook and switches the bank to the relay. An application
that restores its URL can take the webhook back. Give it a relay key and
check `r.BankWebhookPointsHere(ctx, bankClient)` occasionally.

#### Programs that pull their events

A program that cannot accept connections (an app on a phone, a device behind
NAT) pulls its events with a relay key of its own:

```
GET /relay/v1/events/next?after=<cursor>&wait=<0..25>
```

- `200` is one event as the bank sent it, with `X-Sign` and `X-Key-Id`: check
  the signature as for a webhook. `204` means nothing came within `wait`
  seconds. The cursor for the next request is in `X-Mono-Relay-Cursor`.
- Only a later request with the event's cursor in `after` acknowledges it, so
  delivery is at least once: store the cursor after processing and skip
  repeats by id.
- The relay keeps events for a key from its first request on: in memory, up to
  1024 per key and `APIOptions.MaxPullBytes` (64 MiB) over all keys; past that
  the oldest go. After 24 hours without a request they are dropped. `OnError`
  gets what was dropped: the key's id, the number and the reason.
- The cursor is `<epoch>.<number>`. Another epoch, a gap in the numbers, or a
  `204` whose cursor is above your `after` means events may have been dropped:
  read the statement once.
- One request per key at a time (`409 PULL_IN_PROGRESS`). After a client
  disconnects, its turn is free as soon as the server notices, at the latest
  at the end of the wait (25 s at most). The timeouts of the
  HTTP client and of proxies in front of the relay must be longer than `wait`;
  the relay extends the `ReadTimeout` and `WriteTimeout` of `http.Server`
  itself for the time of a wait.

### `acquiring` — test token

The acquiring test token is issued at https://api.monobank.ua/. Same host
and paths, and no money is taken. The SDK cannot tell from the token that it
is a test one, so you declare the mode:

```go
cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TEST_TOKEN"),
    acquiring.WithMode(acquiring.ModeTest))

_, err := cli.SplitReceivers(ctx)
errors.Is(err, acquiring.ErrTestMode) // true, nothing was sent
```

The requests to the bank are the same in both modes. A client in `ModeTest`
only refuses to send:

| Call | Why | How to allow it |
|---|---|---|
| `SplitReceivers`, `SplitReceiverByID` | developers report that split cannot be switched off on a test token, and every later invoice then needs `basketOrder` | `acquiring.WithSplitOnTestToken()`, with a token you can spare |
| `CreateInvoice`, `PaymentDirect`, `WalletPayment` with a `SplitReceiverID` in any basket line | the same | the same |
| `Receipt` | monobank does not support receipts with a test token | no way; mock it with `monobanktest` or check it with a production token |

Ordinary invoices, including ones with a `basketOrder` without split, are
sent. `cli.Mode()` returns the mode, and it shows when the client is printed
with `fmt` and in the records of `monobank.WithLogger` (`mode=test`). A
production token declared `ModeTest` moves real money.

### `acquiring` — server-side helpers & reconciliation

Beyond the raw endpoints, acquiring ships batteries for the common
production tasks:

```go
// 1. A drop-in http.Handler for acquiring webhooks (the acquiring twin of
//    webhook.NewHandler): verify → parse → dedup → callback.
//    Dedup by invoiceId and the body hash; the key auto-refreshes on a bad sig.
//    The key is loaded on the first POST; h.Warm(ctx) loads it now.
h, err := acquiring.NewWebhookHandler(ctx, acquiring.WebhookHandlerOptions{
    Keys: cli, // *acquiring.Client (PubKeyProvider)
    // Dedup defaults to process memory; use a persistent one in prod
    OnEvent: func(ctx context.Context, inv *acquiring.InvoiceStatusResponse) error {
        return fulfil(ctx, inv) // error → 500 → Mono retries; nil → 200
    },
})
if err != nil { return err }
mux.Handle("/mono/webhook", h)

// 2. Reconciliation: finish the status when a webhook is missed. "expired"
//    is sent as a webhook only for a hold that was not finalized in time and
//    for an unpaid invoice created with SaveCardData; for any other unpaid
//    invoice poll the status. Plus diff a statement.
inv, err := cli.PollInvoice(ctx, invoiceID, acquiring.PollOptions{
    Interval: time.Second, Timeout: 2 * time.Minute,
}) // → terminal state or acquiring.ErrPollTimeout; waits out a 408, a 429, a 5xx (but 501, 505) and a lost connection
if err != nil { return err }
stmt, err := cli.Statement(ctx, from, time.Time{}, "")
if err != nil { return err }
rec := acquiring.ReconcileStatement(stmt, local) // local: map[invoiceID]LocalPayment
// Set LocalPayment.Status: without it a failure row passes as a match.
// Refunds are always checked: without LocalPayment.Refunded every one in cancelList is a
// "refund" mismatch.
if !rec.Clean() { /* rec.OnlyRemote / OnlyLocal / Mismatches */ }

// 3. Basket builder with validation (the classic mistakes: missing code, or
//    total != qty*sum). Build cross-checks the basket sum vs the invoice amount.
items, err := acquiring.NewBasket().
    AddItem("Coffee", "SKU-1", 2, money.UAH(45).Minor, acquiring.WithUnit("pcs")).
    AddItem("Tea", "SKU-2", 1, money.UAH(30).Minor).
    Build(money.UAH(120).Minor)
if err != nil { return err }

// 4. Typed API errors ({errCode, errText}) with predicates.
if _, err := cli.InvoiceStatus(ctx, id); err != nil {
    switch {
    case acquiring.IsNotFound(err):        // unknown invoiceId
    case acquiring.IsTooManyRequests(err): // back off
    }
    if e, ok := acquiring.AsAPIError(err); ok { log.Println(e.Code, e.Text) }
}
// For a write look at StatusCode first: after a 200 with the code TMR it may have been done.

// 5. Subscription lifecycle classifier that drives grace logic.
// Keep access during grace only for subscribers who have paid at least once.
// It does not see a cancellation: check sub.Status first.
if sub.Status == acquiring.SubscriptionCancelled { /* keep access until the paid period ends */ return nil }
switch acquiring.ClassifyChargeWithPaid(payment.Status, sub.WalletData.Status, sub.Summary.TotalPaid) {
case acquiring.HealthAwaitingFirstPayment: // wait for the first payment
case acquiring.HealthChargeFailed: // transient — keep access in a grace window
case acquiring.HealthWalletDead:   // card token failed: cancel this subscription, then ask the customer for a new one
case acquiring.HealthActive:       // ok
}
```

- `NewWebhookHandler` mirrors `webhook.NewHandler`: a shared, throttled key
  fetch, `MaxBodyBytes` (default 1 MiB), an `OnError` hook. It takes
  only POST. States of one invoice run one at a time within the
  process, in no guaranteed order: compare `modifiedDate` yourself.
- `OnUnparsed` receives a signed state the SDK cannot read (one with a key
  repeated in its object at any depth too), or one without
  `invoiceId`, `status`, `amount` or `ccy`, or a refund's status
  (`*acquiring.UnparsedWebhook`).
  Without that function: 400, and `ErrWebhookUnparsed` in `OnError`; set at
  least one of the two.
- `Deduper` / `NewMemoryDeduper(n)` — LRU; the handler keys a delivery
  as `invoiceId|sha256(body)`. `DedupKey(inv)` =
  `invoiceId|modifiedDate|status|walletData.status` is for code without
  the body. Without a deduper of your own the handler uses a
  `MemoryDeduper` in process memory; `NoDedup` turns deduplication off.
  `DedupContext` (`ContextDeduper`) for Redis/SQL: a `Has`
  error → 503 without `OnEvent`, an `Add` error → 200 and `OnError`.
  `DedupClaim` (`ClaimDeduper`) for several replicas sharing a store: an
  `OnEvent` error releases the key and answers 500; a panic releases it too
  and then goes on as a panic of the handler (`net/http` aborts the
  response: the connection on HTTP/1.x, the stream on HTTP/2). The zero value
  of `MemoryDeduper` is ready to use (capacity 100,000); once more keys are
  recorded than its capacity, the least recently used one is forgotten, and a
  redelivery with that key runs `OnEvent` again.
- `EventTimeout` (30 s by default) works as in `webhook`: a dropped
  connection does not interrupt `OnEvent`, only this timeout does.
- A bad signature is answered 503, not 401, while the key cannot be
  fetched again: 30 s after any key fetch (including right after `Warm`)
  or while the key provider fails. Mono delivers it again.
- `MaxAge` is off by default and best left off: it measures
  `modifiedDate`, so a delivery that arrives late gets 200 without `OnEvent`,
  and `OnError` gets `ErrWebhookStale`. A state without a `modifiedDate` is
  handled, and `OnError` gets `ErrWebhookNoTimestamp`.
- `NewWebhookHandler` does no network I/O; `WebhookHandler.Warm(ctx)`
  loads the key now and returns an error if it cannot be fetched. Call it
  at startup so the key fetch is not part of the first delivery.
- `InvoiceStatus.IsTerminal()` and `PollOptions.TreatHoldAsTerminal` — for
  auth-then-capture, where the target state is `hold`.
- `AsAPIError` / `Code` / `Is{BadRequest,Forbidden,NotFound,TooManyRequests,InternalError}`
  — fall back to the HTTP status when the body carries no `errCode`; keep the
  monobank sentinels matchable via `Unwrap`.
- `SubscriptionHealth`: `GraceEligible()`, `Terminal()`, `RetainAccess()`.

### `money` — typed amounts

```go
m := money.New(12550, currency.UAH)        // 125.50 UAH
k := money.UAH(125.50)                      // 12550 kopecks — no ×100 confusion
p, err := money.ParseMajor("0.10", currency.UAH) // 10 kopecks, integer math (no float error)
if err != nil { return err }
fmt.Println(money.UAH(125.50).Major())     // 125.5 — back to major units
trip, err := m.Mul(3)                      // → ErrOverflow on MaxInt64*N
if err != nil { return err }
sum, err := m.Add(other)                   // currency mismatch → error
                                           // overflow → ErrOverflow
if err != nil { return err }
fmt.Println(trip)                          // "376.50 UAH"
fmt.Println(money.New(1250, currency.JPY)) // "1250 JPY" — 0 decimals
```

`ParseMajor` refuses digits the currency does not have (`"1.505"` in UAH is an
error), except extra zeros at the end: `"1.500"` is 1.50 UAH. The dot is always
the decimal point.

`Money` serializes as a plain integer (minor units) — wire-compatible with
mono's format. `Money.Major` / `String` honor `currency.Code.Decimals()`,
taken from ISO 4217: UAH/USD/EUR/... (2 decimals), JPY/KRW/VND/...
(0 decimals), KWD/IQD/... (3 decimals), CLF/UYW (4 decimals) all format
correctly without a hardcoded ÷100. The helper
`currency.Code.MinorPerMajor()` returns `10^Decimals` for currency-aware
conversion between decimal-float and int64 minor.

`Add/Sub/Mul` return `ErrOverflow` on int64 boundary — silent wrap on
quarterly-statement-scale aggregates is no longer possible.

### `installment.Money` — UAH with exact-decimal wire format

The installment API is unusual in that it ships money on the wire as
`"total_sum": 2499.99` (decimal float), not as int64 minor units. To
avoid float64 precision loss, the package has a dedicated type:

```go
amt := installment.NewMoney(2499, 99)     // 2499.99 UAH
amt = installment.MoneyFromKopecks(249999)
amt = installment.MoneyFromMajor(2499.99) // rounds half away from zero

// MarshalJSON emits `2499.99` (no quotes); UnmarshalJSON parses via
// the digit string, no float64. 0.10, 0.20, 0.30 round-trip exactly.
```

### `currency`, `mcc` — enums

- `currency.Code(980).String()` → `"UAH"`; `currency.FromAlpha3("USD")` → `840`.
- `currency.Parse("UAH")` and `currency.Parse("980")` both → `980` — accepts
  alpha-3 or the numeric code as a string (corp-api ships either).
- Codes withdrawn from ISO 4217 since 2017 that old statements still have are known
  too: `BYR`, `MRO`, `STD`, `VEF`, `CUC`, `HRK`, `SLL`, `ZWL`, `BGN`.
  `ANG` is read as 532, which is now `XCG`.
- `currency.UAH.Decimals()` → `2`; `currency.JPY.Decimals()` → `0`;
  `currency.BHD.Decimals()` → `3`.
- `mcc.Code(5411).Category()` → `mcc.CategoryGroceries`.
- `mcc.Code(3500).Category()` → `mcc.CategoryHotels` (3000-3299 airlines,
  3300-3499 car rental, 3500-3999 lodging).
- `mcc.Code(5912).Category()` → `mcc.CategoryHealth` (pharmacy override).

### `openbanking` — statuses, amounts and the test certificate

- After starting an authorisation poll `ConsentStatus` until `ConsentStatus.IsValid` (the
  consent can be used) or `ConsentStatus.IsFinal` (it will not become valid any more) is true.
- `CreatePayment` and the calls that start an authorisation return `SCAApproach`, the way of
  confirmation the bank chose; `CreateConsent` and the same calls return `Location`, the address
  of what was created. The SDK reads both from response headers where the spec lists them;
  without the header they are empty.
- `Amount.Money` converts the text of an amount to `money.Money` exactly, or returns `false`
  when it does not fit (for example, with a third decimal).
- `NewSandbox` is a client without a certificate for `RequestTestCertificate` and
  `TestCertificateStatus`. Pass the CSR as PEM or as its base64; only a certificate request is
  accepted, anything else is `ErrInvalidRequest`.

### Paginators

Every endpoint with a natural cursor ships an `iter.Seq2` wrapper:

- `personal.Client.TransactionsRangeIter` — lazy paging over a
  multi-window statement, newest transaction first; a zero `to` means
  "until now", and a `to` before `from` is `bank.ErrInvalidTimeRange`.
  Windows with more than 500 rows per response are drained transparently
  (Mono returns the newest 500 rows with no offset cursor, in an order
  the corporate spec says not to rely on; the SDK moves `to` to the
  oldest second of the page by its `time` and drops repeats of that
  second by id). When one second holds 500 rows or more, the rest cannot
  be fetched, and the iterator returns `bank.ErrStatementOverflow`.
- `corporate.Client.TransactionsRangeIter` — same for corp-API (no
  pacing: the corporate spec sets no statement rate limit).
- `business.Client.ContactsAll` / `SearchContactsAll` — salary
  contacts.
- `business.Client.StatementAll` — time cursor from the oldest
  operation to the newest (`direction=DOWN`, as the spec describes it);
  `pageSize` 0 means 500; a second that does not fit in a page is read
  with one page of 500,
  and a second with 500 operations or more is reported with
  `business.ErrStatementOverflow`.
- `openbanking.Client.TransactionsAll` — a statement by its `pageId` cursor: of each page
  the booked entries, then the pending ones. A cursor that repeats is
  `openbanking.ErrRepeatedPage`, a link without one is `openbanking.ErrUnreadablePageLink`.
- `acquiring.Client.SubscriptionListAll` / `SubscriptionPaymentsAll` —
  subscriptions and their payments. Do not change subscriptions inside the
  loop: the rest of the list moves, and some are never seen. Collect the IDs first.

All honor `break` (stop further HTTP calls) and `ctx.Done()`.

### `monobanktest` — fake monobank for tests

```go
srv := monobanktest.NewServer(t)
srv.WithClientInfo(&bank.ClientInfo{ID: "c1", Name: "Test"})
cli := personal.New("token", srv.Option())

info, err := cli.ClientInfo(ctx) // returns whatever you wired above
if err != nil { t.Fatal(err) }
```

Builders cover the typical scenarios: client info, statements over a
range, rates, webhook events. Concurrency-safe.

For integration tests of acquiring webhook verification there is a signed-body
generator — no need to hand-roll ECDSA keys:

```go
signer := monobanktest.NewAcquiringWebhookSigner(t)         // P-256 keypair
srv := monobanktest.NewServer(t).WithAcquiringPubKey(signer) // serves /api/merchant/pubkey
cli := acquiring.New("tok", srv.Option())
h, err := acquiring.NewWebhookHandler(ctx, acquiring.WebhookHandlerOptions{
    Keys: cli, OnEvent: onEvent,
})
if err != nil { t.Fatal(err) }

body := signer.MarshalBody(t, &acquiring.InvoiceStatusResponse{
    InvoiceID: "p2_x", Status: acquiring.InvoiceSuccess, Currency: 980,
})
req := signer.Request(t, "POST", "/webhook", body) // X-Sign set
h.ServeHTTP(rec, req)                              // signature verifies against the real key
```

`monobanktest.NewPersonalWebhookSigner(t)` signs the webhooks of the personal and
corporate APIs the same way (`X-Sign` and `X-Key-Id`). Its key is served by
`srv.WithPersonalWebhookKey(signer)`, or pass the `signer` itself as the handler's `Keys`.

### `otelmonobank` — OpenTelemetry

```go
import (
    "go.opentelemetry.io/otel"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/otelmonobank"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

cli := personal.New(token, otelmonobank.WithTracer(otel.Tracer("my-app")))
```

Every HTTP call (retries included) becomes its own span with attributes
`http.request.method`, `http.response.status_code`, `server.address`, `server.port`, `url.template`,
`url.full`, `error.type`, `http.request.resend_count`, as the OpenTelemetry conventions name them. A span is
named `GET /personal/statement/{account}/{from}/{to}`: values in the path are replaced by the route template
(by `REDACTED` in `url.full`) and the query is left out. The span kind is `Client`; the status is `Error`
for a transport failure and an HTTP status of 400 and above, and otherwise unset (also for a
refusal of the bank with an `errCode` in a 200, which the call itself returns, and for a request
cancelled through its context). Lives in a separate
sub-module so OTel doesn't get pulled into projects that don't use it.

### Undocumented behaviour reports

The [`undocumented`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/undocumented)
package sets what the SDK does when monobank answers in a way its documentation does not describe:
a body that does not decode, an unknown enum value, or an undocumented status or error body.
Reports come from the clients of all packages (`jar` only for a 200: its API has no published
spec) and from the webhook handlers (`webhook`, `acquiring`, `corporate`, `installment`,
`business`), the latter only for events with a valid signature. A report changes neither the
result of a call nor its error. When an answer lacks a field that the call needs, the SDK only
logs the warning: this case is not sent and `OnReport` does not get it.

A new field that the SDK's model lacks breaks nothing, so the SDK looks for one only with
`OnReport` or `Autoreport` set: in the first successful answer of an endpoint, or event, and then
at most once an hour. A report does not show the field's name, only the place and the JSON type; a
`null` does not count. The look reads the body again: about 10 ms for a statement of 500 rows.

By default the SDK logs one warning per report and process, with a link to a prefilled issue,
and sends nothing. Only the application turns sending on, in `main`:

```go
undocumented.Configure(undocumented.Config{Autoreport: true})
```

Reports then go to `https://monobank.ishawyha.dev/report/v1`, the server of the SDK's
maintainer. It stores a report, and once an hour it opens public issues in this repository from
the stored reports, at most 5 new ones a day, or updates those there are. The counter in an
issue is the number of days on which the behaviour was seen, not of reports. What is sent:

- the SDK version, the OS and architecture, the UTC day;
- the kind of report, the endpoint as the documentation spells it or the webhook's name, what
  the SDK did and, for a webhook, the status it answered;
- the client's package and the names of the options set, the names of the query parameters,
  the attempt number;
- the status, the content type and the header names from fixed lists, how many other headers
  there were, whether there were rate limit headers and `Retry-After`;
- the request's and the answer's bodies as JSON types under the names the SDK knows; any other
  key is `?`;
- for a webhook, that its signature was valid; and whether a body was cut to fit the size
  limit;
- the field and the JSON types expected and received; for an unknown enum value also its
  length and character class (`camelCase`), except for `gender` and `documentType`.

Never sent: values, ids, names, amounts, tokens, header and query values, unknown key names.
As with any request, the server sees the IP address: the program's, or that of the proxy set
in the environment (`HTTPS_PROXY`), which reports go through too.

Each report goes once per process, in the background, at most 2 at a time and 20 an hour, within 5
s. Nothing is sent from test binaries, `go run`, debug builds, an SDK version that is not a
release, a client with a base URL set by the application (also the same one) or a changed HTTP
client, or a webhook receiver whose keys do not come from the SDK's own client. Reports of
`business` webhooks and `installment` callbacks are never sent: the application gives the secret
that they are checked with, so the event may not be the bank's. The warning and `OnReport` still
work for them. A report with an endpoint or a field name outside the list shared with the server
is not sent either. Production Open Banking needs a client certificate, so its HTTP client is
always a changed one and its reports are never sent; the warning and `OnReport` work.

`Config.OnReport` gives the reports to your code, with or without `Autoreport`;
`monobanktest.CaptureReports(t)` gives them to a test.

## Examples

Runnable programs in [`examples/`](examples/):

| Directory | What it shows |
|---|---|
| `examples/personal` | ClientInfo, 7-day statement, MCC categories |
| `examples/corporate` | ECDSA auth, polling for client approval |
| `examples/business` | Account list + 7-day statement |
| `examples/business-webhook` | Token endpoint and receiver of corp-api payment webhooks: token, signature, dedup, `OnUnparsed` |
| `examples/acquiring` | Create invoice, poll to a final state |
| `examples/installment` | Sandbox flow: create → state → confirm |
| `examples/openbanking` | PSD2: consent → authorisation → accounts and balances (mTLS) |
| `examples/jar` | Lookup a jar by longJarId or short clientId |
| `examples/webhook` | HTTP server with ECDSA verification + dedup |
| `examples/relay-charity` | Registering the ticket desk of a charity event with a relay: key, `SetWebHook`, `ClientInfo` |

Each one runs as `go run ./examples/<name>` with the matching env
(`MONO_TOKEN`, `MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET`,
`MONO_BUSINESS_WEBHOOK_LOGIN`+`MONO_BUSINESS_TOKEN_SECRET`+`MONO_BUSINESS_SIGNING_SECRET`, `MONO_ACQUIRING_TOKEN`,
`CHAST_STORE_ID`+`CHAST_SECRET`, `LONG_JAR_ID`, etc.).

## Documentation

Full godoc per package, type, and function at
<https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2>.

Wire identifiers (HTTP headers, JSON keys) stay in English — exactly as
the API itself uses them.

- [`CHANGELOG.md`](CHANGELOG.md) — release history (Keep a Changelog).
- [`SECURITY.md`](SECURITY.md) — how to privately report a vulnerability.
- [`CONTRIBUTING.md`](CONTRIBUTING.md) — how to send a PR.

## Compatibility

- Go: 1.26+ for the root module and `otelmonobank`, 1.27+ for `laravelmonobank`.
- Verified on 1.26.x and 1.27.x in CI.
- Race-clean — `go test -race ./...` passes.

## Relation to vtopc/go-monobank

The upstream is intentionally minimal: thin wrappers around Personal and
Corporate Open APIs only, no server-side helpers, no enums, no corp-api
or acquiring. This SDK leaves every upstream endpoint where it is and
adds the rest. Want batteries included — pick this; want a thin layer —
pick the upstream.

The MIT license carries upstream copyright forward (see [LICENSE](LICENSE)).

## License

MIT — see [LICENSE](LICENSE).
