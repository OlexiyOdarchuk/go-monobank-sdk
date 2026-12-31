# go-monobank-sdk

[🇺🇦 Українська](README.md) · 🇬🇧 English

[![Go Reference](https://pkg.go.dev/badge/github.com/OlexiyOdarchuk/go-monobank-sdk/v2.svg)](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)
[![CI](https://github.com/OlexiyOdarchuk/go-monobank-sdk/actions/workflows/ci.yaml/badge.svg)](https://github.com/OlexiyOdarchuk/go-monobank-sdk/actions/workflows/ci.yaml)
[![codecov](https://codecov.io/gh/OlexiyOdarchuk/go-monobank-sdk/branch/main/graph/badge.svg)](https://codecov.io/gh/OlexiyOdarchuk/go-monobank-sdk)
[![Go Report Card](https://goreportcard.com/badge/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)](https://goreportcard.com/report/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)
[![MIT License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

An unofficial Go SDK for the public monobank APIs: personal, corporate (with monoКЕП
signatures), business (corp-api), acquiring, Покупка частинами (installments), Open Banking
and public jars. It also has what a server needs around them: `http.Handler`s that check
the bank's signature and skip repeats, a relay that passes events on to several programs,
limits and retries, typed amounts, currencies and MCC, and a fake bank for tests.

| What you want to do | Package | Section |
|---|---|---|
| Take donations and payments for a charity fundraiser | `jar`, `webhook` | [Take payments into a jar](#take-payments-into-a-jar) |
| Take payments for goods and services | `acquiring` | [Take payments as a business](#take-payments-as-a-business) |
| Sell in parts (Покупка частинами) | `installment` | [Installments](#installments) |
| Read your own accounts and statement | `personal` | [Personal API](#personal-api), [Paginators](#paginators) |
| Pay from your own card | `personal` | [Payments from a personal card](#payments-from-a-personal-card) |
| Learn about every operation at once | `webhook` | [Webhooks](#webhooks) |
| Pass the events on to several programs | `webhook/relay` | [Relay](#webhookrelay--forwarding-events-to-other-programs) |
| Work with a company's accounts, payments and salaries | `business` | [Business API](#business-api) |
| Read your clients' accounts with their permission, sign documents | `corporate` | [Corporate API](#corporate-api) |
| Work as a PSD2 provider | `openbanking` | [Open Banking](#open-banking) |
| Test without the bank | `monobanktest` | [Tests without the bank](#tests-without-the-bank) |

Also: [ready programs to copy](#ready-programs), [retries, limits, errors and
masking](#what-every-client-does), [use with AI](#use-with-ai).

## Installation

```bash
go get github.com/OlexiyOdarchuk/go-monobank-sdk/v2
```

Go 1.26 or newer. Each package is imported on its own.

| API | Package | Access | Specification | Endpoints |
|---|---|---|---|---|
| Personal | [`personal`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal) | a token from [api.monobank.ua](https://api.monobank.ua/) | [docs](https://api.monobank.ua/docs/) | 6 |
| Rates and the bank's key | [`bank`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank) | none | [docs](https://api.monobank.ua/docs/) | 2 |
| Corporate and monoКЕП | [`corporate`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate) | an ECDSA key | [docs](https://monobank.ua/api-docs/providers) | 17 |
| Business (corp-api, legal entities) | [`business`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business) | the company's token | [docs](https://corp-api.monobank.ua/) | 27 |
| Acquiring | [`acquiring`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring) | the merchant's token, or a [test one](#acquiring--test-token) | [docs](https://monobank.ua/api-docs/acquiring) | 35 |
| Покупка частинами | [`installment`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment) | a store id and secret | [docs](https://monobank.ua/api-docs/chast) | 16 |
| Open Banking (PSD2) | [`openbanking`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking) | a client certificate (mTLS) | [docs](https://ob.mono.bank/) | 17 |
| Public jars | [`jar`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar) | none | [community docs](https://github.com/andrew-demb/monobank-api-community-docs) | 2 |

There is no official API for public jars (monobank support, December 2026): `jar` uses two
endpoints that the community has described.

The other packages: `webhook` and `webhook/relay` receive and pass on events, `auth` signs
requests, `money`, `currency` and `mcc` are value types, `monobanktest` is for tests,
`undocumented` has the [reports](#undocumented-behaviour-reports). `otelmonobank`
(OpenTelemetry) and `laravelmonobank` ([Laravel Go](laravelmonobank/), Go 1.27) are modules
of their own.

## First programs

The first program is whole. The other fragments are the body of a function that returns an
error, with `ctx` from `context.WithTimeout`.

### Personal API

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
    ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
    defer cancel()

    info, err := personal.New(os.Getenv("MONO_TOKEN")).ClientInfo(ctx)
    if err != nil {
        log.Fatal(err)
    }
    for _, account := range info.Accounts {
        fmt.Println(account.Type, account.Balance)
    }
}
```

The bank allows this call once in 60 seconds. For a statement see
[Paginators](#paginators) and [`examples/spending`](examples/spending).

### Webhook

```go
h, err := webhook.NewHandler(ctx, webhook.Options{
    Keys: bank.New(), // the bank's public key, loaded and refreshed by the handler
    OnEvent: func(_ context.Context, e *webhook.Response) error {
        log.Printf("transaction %v", e.Data.Transaction) // prints masked
        return nil
    },
    OnError: func(err error) { log.Printf("webhook: %v", err) },
})
if err != nil {
    return err
}
if err := h.Warm(ctx); err != nil { // loads the key before the first event
    return err
}
// secret: at least 32 letters and digits that only you and the bank know,
// for example from "openssl rand -hex 32".
http.Handle("/webhook/"+secret, h)
```

Then give the bank the address, once:
`personal.New(token).SetWebHook(ctx, "https://example.com/webhook/"+secret)`.
[`examples/webhook`](examples/webhook) is a whole server that also stops gracefully. More:
[Webhooks](#webhooks).

### Acquiring

```go
cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))
invoice, err := cli.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{
    Amount:      100_00, // in kopiykas: 100.00 UAH
    Currency:    currency.UAH,
    PaymentType: acquiring.PaymentDebit,
    MerchantPaymInfo: &acquiring.MerchantPaymInfo{
        Reference:   "order-42-1", // a new one for every attempt to pay
        Destination: "Order 42",
    },
    WebHookURL: "https://shop.example/monobank/invoice",
})
if err != nil {
    return err // may mean "not known", see the link below
}
fmt.Println("Pay here:", invoice.PageURL)
```

The buyer's return to your site proves no payment: wait for the webhook or call
`PollInvoice`. [`examples/shop`](examples/shop) goes from the invoice through the webhook and
the reconciliation to the refund. More:
[Take payments as a business](#take-payments-as-a-business).

### Business (corp-api)

```go
cli := business.New(os.Getenv("MONO_BUSINESS_TOKEN"))
accounts, err := cli.Accounts(ctx)
if err != nil {
    return err
}
for _, account := range accounts {
    fmt.Println(account.BalanceMoney())
}
```

More: [Business API](#business-api) and [`examples/business`](examples/business).

### Corporate

```go
key, err := os.ReadFile("mono-corp.key")
if err != nil {
    return err
}
maker, err := auth.NewCorpAuthMaker(key)
if err != nil {
    return err
}
cli, err := corporate.New(maker)
if err != nil {
    return err
}
request, err := cli.Auth(ctx, "https://yourapp.example/callback", auth.PermSt, auth.PermPI)
if err != nil {
    return err
}
// Show the client this link, then call cli.CheckAuth(ctx, request.RequestID)
// until it returns no error. Store the whole RequestID.
fmt.Println(request.AcceptURL)
```

More: [Corporate API](#corporate-api) and [`examples/corporate`](examples/corporate).

### Покупка частинами

```go
cli, err := installment.New(os.Getenv("CHAST_STORE_ID"), os.Getenv("CHAST_SECRET"),
    installment.WithBaseURL(installment.BaseURLSandbox))
if err != nil {
    return err
}
order, err := cli.CreateOrder(ctx, &installment.CreateOrderRequest{
    StoreOrderID: "ORD-001",
    ClientPhone:  "+380501234561", // in the sandbox a phone that ends in 1 succeeds
    TotalSum:     installment.NewMoney(2499, 99),
    Invoice: installment.CreateOrderInvoice{
        Number: "INV-001", Date: "2026-12-31", Source: installment.SourceInternet,
    },
    AvailablePrograms: []installment.Program{{AvailablePartsCount: []int{3, 6}}},
    Products: []installment.Product{
        {Name: "Kit", Count: 1, Sum: installment.NewMoney(2499, 99)},
    },
    ResultCallback: "https://shop.example/monobank/chast",
})
if err != nil {
    return err
}
// Then OrderState until WAITING_FOR_STORE_CONFIRM, hand over the goods, ConfirmOrder.
fmt.Println(order.OrderID)
```

More: [Installments](#installments) and [`examples/installment`](examples/installment).

### Open Banking (PSD2)

```go
httpClient, err := openbanking.NewMTLSHTTPClientFromFiles("qwac.pem", "qwac.key", "")
if err != nil {
    return err
}
cli := openbanking.New(
    monobank.WithBaseURL(openbanking.BaseURLStage), // leave it out in production
    monobank.WithHTTPClient(httpClient),
)
// consentID comes from CreateConsent, after the customer has approved the consent.
accounts, err := cli.Accounts(ctx, openbanking.AccountsOptions{
    AccountOptions: openbanking.AccountOptions{ConsentID: consentID, PSUIPAddress: customerIP},
    WithBalance:    true,
})
if err != nil {
    return err
}
fmt.Println(accounts) // prints masked
```

[`examples/openbanking`](examples/openbanking) has the whole way with the consent. More:
[Open Banking](#open-banking).

### Jar

```go
id, err := jar.ParseShareLink("https://send.monobank.ua/jar/AAAAAAAAAA")
if err != nil {
    return err
}
cli, err := jar.New()
if err != nil {
    return err
}
short, err := cli.ByShortID(ctx, id) // has the stricter limit: call it once
if err != nil {
    return err
}
info, err := cli.ByLongID(ctx, short.LongJarID) // store LongJarID and use this one
if err != nil {
    return err
}
fmt.Println(info.Money(), "of", info.GoalMoney())
```

More: [Take payments into a jar](#take-payments-into-a-jar) and
[`examples/fundraiser`](examples/fundraiser).

## Ready programs

Each directory in [`examples/`](examples/) is a program: `go run ./examples/<name>`. The
comment at the top of its `main.go` lists the environment variables. CI builds them all.

| I want to | Program |
|---|---|
| see accounts, a statement of 7 days and the MCC categories | [`personal`](examples/personal) |
| count the spending of a period by MCC category | [`spending`](examples/spending) |
| receive the events of a card, with a graceful stop | [`webhook`](examples/webhook) |
| pass the events of one token on to two programs | [`relay`](examples/relay) |
| let a program see the donations into one jar without the bank token | [`relay-charity/owner`](examples/relay-charity/owner) for the owner, [`relay-charity`](examples/relay-charity) for the program |
| show the progress of a fundraiser and make a link for a donation | [`fundraiser`](examples/fundraiser) |
| read a jar by either of its ids | [`jar`](examples/jar) |
| sell: invoice, webhook, reconciliation, refund, unknown outcomes | [`shop`](examples/shop) |
| create one invoice and wait for its final status | [`acquiring`](examples/acquiring) |
| read the company's accounts and statement | [`business`](examples/business) |
| receive the company's payment events | [`business-webhook`](examples/business-webhook) |
| get a client's permission by the corporate API | [`corporate`](examples/corporate) |
| sell in parts, in the sandbox | [`installment`](examples/installment) |
| go from a consent to balances in Open Banking | [`openbanking`](examples/openbanking) |

Short examples of single functions are on
[pkg.go.dev](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2) under "Examples"
of each package.

## Take payments into a jar

For a charity fundraiser: tickets to an event, a fair, an auction, selling things for the
benefit of the fundraiser. A link with the amount and a code in the comment, confirmation by a
webhook or the statement.

> Selling goods or services for yourself? Use [acquiring](#take-payments-as-a-business): a jar
> is officially not meant for that. Accepting payments is regulated by the National Bank of
> Ukraine.

For example, a ticket to a charity event for a donation of 500 UAH or more. The link opens the
jar with the amount and the guest's code filled in; any QR library can draw it for a poster:

```go
// shortID is the id of the jar's share link, send.monobank.ua/jar/<shortID>.
link, err := jar.PayLink(shortID, money.New(500_00, currency.UAH), code)
if err != nil {
    return err
}
fmt.Println(link) // https://send.monobank.ua/jar/<shortID>?a=500&t=%6B%37%71…
```

A guest can change both fields, so confirm a donation by the jar's event and not by the link.
Check everything the ticket depends on: the jar, the amount and the comment.

```go
onEvent := func(ctx context.Context, e *webhook.Response) error {
    t := e.Data.Transaction
    // jarID is the id of the fundraiser's hryvnia jar; the amount is in kopiykas.
    if e.Data.AccountID != jarID || t.Amount.Minor < 500_00 {
        return nil // not a donation for a ticket
    }
    // IssueTicket is yours. It issues once per t.ID and remembers it in a
    // database: the same event can arrive twice.
    return tickets.IssueTicket(ctx, t.ID, t.Comment)
}
```

- `jarID` is the id of the jar in `Jars` of `ClientInfo`, and the webhook is the one of the
  [owner's token](#webhook). Without a server, look for the same amount and comment in the
  statement of the jar.
- The bank does not document the parameters `a` and `t`, and the page can change. It ignores an
  amount outside the jar's limits (10 to 29 999 UAH on the jars checked); `PayLink` does not
  check this, because each jar has its own.
- The balance needs no token. `ByShortID` finds the jar by its share link, but its host has the
  stricter limit, so store `LongJarID` and read `ByLongID` from then on. When an answer of
  `ByShortID` has no balance, `HasJarAmount` is false. Both are retried as reads.

[`examples/fundraiser`](examples/fundraiser) shows the progress and makes the link.

### Don't want to give the program your token?

Then run a [relay](#registering-applications-with-the-relay) with your token yourself, and give
the program, such as a ticket desk or a screen with donations, a relay key limited to credits to
that one jar. [`examples/relay-charity/owner`](examples/relay-charity/owner) is your side,
[`examples/relay-charity`](examples/relay-charity) is the program's.

- The program gets only the events of its key, as the bank sent them. So it sees the amount, the
  comment, often the payer's name in the description, and the balance of the jar after the
  payment.
- Besides events, the key shows the program only itself: `ClientInfo` of the relay has the key's
  id and name and the webhook registered with it, and `/relay/v1/whoami` its scope. There are no
  accounts, no other balances and no statement.

## Take payments as a business

For goods and services: acquiring with an invoice, a payment page, a webhook and refunds. With
a test token no money is taken.

> Raising money for charity? [A jar](#take-payments-into-a-jar) is enough.

[`examples/shop`](examples/shop) is the whole way of one order, and the
[first program](#acquiring) shows the invoice.

### When the outcome is not known

Calls that create an invoice, charge, refund, capture or close one are sent once. After an
error that `monobank.MayHaveBeenDone` finds true, the bank may have done the work, so do not
send another charge or refund at once. In short:

1. Give every attempt its own `Reference` (a refund its own `ExtRef`) and store it before the
   call.
2. `monobank.NotSent(err)` or a 4xx other than 408: nothing was done, and a new attempt is
   allowed. This holds while nothing of your own, a proxy for example, repeats requests.
3. Otherwise look: for a payment, the rows of `Statement` with that `Reference`; for a refund,
   `CancelList` of `InvoiceStatus` with that `ExtRef`. Not found is still "not known": look
   again later.
4. If it stays unknown, a person checks it in the merchant cabinet or with the bank's support.

There is one easy case: after a lost `CreateInvoice` without `QrID` a new invoice is safe,
because the buyer never got the page of the lost one. `PaymentDirect`, `WalletPayment` and
`SyncPayment` charge at once, so it does not apply to them. After a lost `SubscriptionEdit`
with a refund, wait for the bank to confirm the outcome.

Before a new charge for the same order, close its earlier invoices too: one in `created` can
still be paid. The exact rules are in
["Unknown
outcomes"](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring#hdr-Unknown_outcomes)
and ["Unusable
answers"](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring#hdr-Unusable_answers).

### Before you ship the goods

- **The event.** Compare `InvoiceID` with the one `CreateInvoice` returned, and `Amount` and
  `Currency` with the order: an equal `Reference` is not enough. States can come in any order:
  compare `ModifiedDate`.
- **An invoice that expired** usually sends no webhook. `PollInvoice` waits for the final
  status and gets over a lost connection, a 429 and a 5xx.
- **Statement.** No status shows a refund: refunds are only in the row's
  `CancelList`, so check it before you ship.
- **QR cash desk.** An invoice is yours if `InvoiceStatus` shows your
  `Reference`, amount and currency; do not reset the amount of another one. The docs do not say that
  `QRResetAmount` makes an invoice unpayable, so close it too with `RemoveInvoice`. After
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

### Webhook and helpers

```go
h, err := acquiring.NewWebhookHandler(ctx, acquiring.WebhookHandlerOptions{
    Keys: cli,
    OnEvent: func(ctx context.Context, invoice *acquiring.InvoiceStatusResponse) error {
        return orders.Update(ctx, invoice) // yours
    },
    OnError: onError,
})
if err != nil {
    return err
}
http.Handle("/monobank/invoice", h)

// Once a day. A statement that came with an error is not complete: do not compare it.
statement, err := cli.Statement(ctx, from, to, "")
if err != nil {
    return err
}
// local is your record: map[string]acquiring.LocalPayment by invoice id.
result := acquiring.ReconcileStatement(statement, local)
if !result.Clean() {
    log.Print(len(result.OnlyRemote), len(result.OnlyLocal), len(result.Mismatches))
}

// A basket whose lines have to add up to the amount of the invoice.
items, err := acquiring.NewBasket().
    AddItem("Coffee", "SKU-1", 2, money.UAH(45).Minor, acquiring.WithUnit("pcs")).
    AddItem("Tea", "SKU-2", 1, money.UAH(30).Minor).
    Build(money.UAH(120).Minor)
if err != nil {
    return err
}
fmt.Println(len(items)) // goes into MerchantPaymInfo.BasketOrder
```

- The handler works as in [Webhooks](#webhooks); a repeat is told by the invoice and the hash
  of the body. Leave `MaxAge` off: it measures when the invoice changed, not when the event was
  sent. An event that cannot be read is answered 400 without `OnUnparsed`. To check a signature
  yourself, use `acquiring.VerifyWebhook` with the key from `cli.PubKey`.
- In `LocalPayment` set `Status`, and `Refunded` for what you returned: without them a failed
  payment passes as a match, and every refund is a mismatch.
- `acquiring.AsAPIError`, `acquiring.Code` and `acquiring.IsNotFound` with its siblings read the
  bank's `errCode`.
- `acquiring.ClassifyChargeWithPaid` tells what to do with a subscriber: `HealthActive`,
  `HealthAwaitingFirstPayment`, `HealthChargeFailed` (keep the access for a while),
  `HealthWalletDead` (cancel and ask for a new card). It does not see a cancellation: check the
  status of the subscription for `SubscriptionCancelled` first, and keep the access until the
  end of the paid period.

The package also has holds (`FinalizeInvoice`, `FinalizeInvoicePartial`), refunds
(`CancelInvoice`, `CancelInvoicePartial`), tokenized cards, subscriptions, QR cash desks, fiscal
receipts, the monopay button (`SignMonoPayOrder`), split payments, T2P and POS terminals, and
payments by card number for merchants with PCI DSS. `SuccessURL` and `FailURL` of an invoice work
after monobank support enables them; `WithAppURL` also asks for a link that opens the app.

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

## Installments

```go
h, err := installment.NewCallbackHandler(installment.CallbackHandlerOptions{
    Client: cli,
    OnEvent: func(ctx context.Context, info *installment.OrderStateInfo) error {
        return orders.QueueCheck(ctx, info.OrderID) // yours
    },
    OnError: onError,
})
if err != nil {
    return err
}
http.Handle("POST /monobank/chast", h)
```

- **Take a callback as a hint** and read the state with `OrderState`: the signature covers no
  time, and a callback can come twice or not at all. So check an order without a callback too.
- **The order of steps.** On `WAITING_FOR_STORE_CONFIRM` hand over the goods, once per
  `order_id`, then call `ConfirmOrder`. If that fails, read `OrderState` again. The goods of a
  QR cart are handed over at `SUCCESS/ACTIVE`, without `ConfirmOrder`.
- **Whether it was sold** is told by `info.IsPaid()`, not by `SUCCESS` alone: a returned order
  has that too.
- Repeats are skipped as in [Webhooks](#webhooks), by the order and its state. A store that
  lasts matters here as well.
- Your own HTTP code can use `cli.VerifyCallback` and `installment.ParseCallback`. A signature
  of another length is `installment.ErrCallbackBadLength`, one that does not match is
  `installment.ErrCallbackSignatureMismatch`.
- `installment.Money` holds kopiykas and writes them as `2499.99`, the way this API wants it,
  without `float64`: `installment.NewMoney(2499, 99)`, `installment.MoneyFromKopecks(249999)`.
- An empty `Program.Type` is sent as `payment_installments`. The specification marks the field
  as unused; it is sent for compatibility.

## Payments from a personal card

Enable payments for the token at [api.monobank.ua](https://api.monobank.ua/); without that all
three methods return 403. `CreatePayment` sends a request for confirmation to the client's
app: no money moves until the client confirms.

```go
created, err := cli.CreatePayment(ctx, personal.PaymentCreateRequest{
    ExternalID: orderID, // yours, unique
    Receiver:   personal.PaymentReceiver{Type: personal.PaymentReceiverPhone, Phone: phone},
    Amount:     money.New(150_00, currency.UAH),
    Purpose:    purpose, // 3 to 420 characters
})
if err != nil {
    return err
}
status, err := cli.PaymentStatus(ctx, created.PaymentID) // store PaymentID
if err != nil {
    return err
}
fmt.Println(status.Status)
```

- **After an error.** The request is sent once. If `monobank.MayHaveBeenDone(err)` is true,
  repeat the call with the same `ExternalID`: the bank refuses a repeated one for 24 hours, so
  there will be no second payment. A 4xx answer to the repeat refuses only the repeat: do not
  take a new `ExternalID` because of it.
- **The account.** Set `Account` to the `AccountID` of a hryvnia account from `ClientInfo`,
  or the bank chooses the card. From a `fop` account money goes only to the client's own card
  (`PaymentReceiverCard`), and the purpose has at least 6 characters.
- **The receiver** is checked before sending: an IBAN is UA and 27 digits, a card has 13 to 19
  digits with a valid check digit, a phone is `0XXXXXXXXX` or `380XXXXXXXXX`.
- **The final status.** Set `CallbackURL` to an https address of its own. Without it the bank
  sends the status to the token's webhook, where `webhook.Options.OnPayment` gets it if it is
  signed. The specification mentions no signature, so read `PaymentStatus` before you act.
- **Cancelling.** `CancelPayment` works while the payment waits for confirmation. After an
  error do not repeat it, read `PaymentStatus`. For `personal.PaymentPartiallyCompleted` look
  at `Legs`, one for each card.

## Webhooks

What the handler answers:

| Request | Answer |
|---|---|
| an empty body: the bank checks the address | 200, nothing is called |
| no valid `X-Sign` | 401 |
| the key cannot be loaded now | 503, the bank comes again |
| an event that was already processed | 200, `OnEvent` is not called |
| `OnEvent` returned nil | 200 |
| `OnEvent` returned an error | 500, the bank comes again |
| an account that is not in `Options.Accounts`, when it is set | 200, `OnOtherAccount` is called |
| an event the SDK cannot read | `OnUnparsed` decides; without it 200 and an error in `OnError` |

- **Repeats.** The bank repeats a delivery after 60 and 600 seconds, and after three failures
  the webhook is off until you call `SetWebHook` again (bank support, 2026-12-30). By default
  the handler remembers 100,000 events in memory. In production give it a store that lasts,
  one of:
  - `Dedup` or `DedupContext`: a check and a record, for one process;
  - `DedupClaim` or `DedupToken`: an atomic claim, for several replicas. The lease has to be
    longer than `EventTimeout` plus 4 s (plus 8 s with a relay) and shorter than 60 s.
- **Time.** The bank hangs up after 5 s, but `OnEvent` goes on with its own context for up to
  `EventTimeout`, 30 s by default. Put longer work in a queue.
- **Whose event it is.** A valid signature says that the event is from monobank, not that it
  is for your server. So keep the random part of the address to yourself, also out of access
  logs, and set a new address when it becomes known. `Options.Accounts` lets only listed
  accounts and jars through. Take their ids from `ClientInfo`, and add those it does not list:
  cards that somebody shared with you and auxiliary jars.
- **Events the SDK cannot read.** Set `OnUnparsed` or at least `OnError`, or they leave no
  trace. `Unparsed.Message()` has a link to a filled-in issue; read it before you submit it.
- **The server.** Set `ReadHeaderTimeout` and `ReadTimeout` of `http.Server`. The handler
  gives the body 10 s (`BodyTimeout`) and 1 MiB (`MaxBodyBytes`).
- `DeleteWebHook` switches the webhook off. The corporate, acquiring, business and installment
  handlers work the same way, with answers that suit their API.

### Stopping the server

On SIGTERM let the events in progress finish, as [`examples/webhook`](examples/webhook) does:

1. With a relay, call `Relay.Shutdown` with a timeout of its own, for example 10 s.
2. Call `http.Server.Shutdown` and then the handler's `WaitForHandlers`, with one context for
   both that lasts 15 s longer than `EventTimeout`: 45 s by default. `Shutdown` alone does not
   wait for an event over HTTP/2 whose connection the bank has closed.
3. Give the container more time than all of this together. The defaults are too short: Docker
   gives 10 s (`docker stop --timeout`, `stop_grace_period`), Kubernetes 30 s
   (`terminationGracePeriodSeconds`).

After the first signal call the `stop` of `signal.NotifyContext`, so that a second one ends
the process at once.

## `webhook/relay` — forwarding events to other programs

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
// Then srv.Shutdown and h.WaitForHandlers, see "Stopping the server".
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

### Registering applications with the relay

Another program can register its webhook with the relay by a key, as it would with the bank by a
token. For a charity event, put the jar ID in `Options.Accounts`, enable `Options.API` with the
bank handler's `IngressURL` and a `StateFile` for keys and URLs, and limit the ticket desk to
credits to that jar:

```go
desk, err := r.IssueKey(ctx, relay.KeyRequest{
    Name: "tickets", Scope: relay.Filter{Accounts: []string{jarID}, Direction: relay.Credit},
})
```

Give `desk.Key.Reveal()` to the program over a private channel: the relay cannot show the key
again. Serve `r.APIHandler()` at the root of its own HTTPS host. The program uses that host and
the key with `personal.New`, and takes the key for checking signatures from the bank itself. Both
sides are in [`examples/relay-charity`](examples/relay-charity).

`SetWebHook` checks an HTTPS URL by GET (exactly 200 within 5 seconds).
`ClientInfo` returns the first URL and `DeleteWebHook(ctx)` clears the key's
slots. A key defaults to one slot. Use `/relay/v1/targets` to list, filter,
pause or delete targets. Both the key scope and the target filter apply.
A registered target is removed after a failed attempt when nothing was delivered to it for 24
hours and at least three events could not be. The state file holds the targets' full URLs: keep
it as a secret.

One process at a time works with a state file: `relay.New` locks the file
`<StateFile>.lock` beside it, waits up to 30 seconds for the previous process
to end, and then returns `relay.ErrStateFileInUse`. In a deployment, stop the
old process first (in Kubernetes, the `Recreate` strategy): if it is stopped
only once the new one is ready, the new one does not start. The old process's
`Shutdown` has to fit into these 30 seconds. The file is free before
the port is, so a new process on the same machine should retry `net.Listen`, as
[`examples/relay`](examples/relay) does. Keep the file on a local disk. Its directory has
to exist: without it `relay.New` returns an error. Give
every process the same path: a state file reached through a symbolic or a
hard link counts as another file for the lock.

Once the ingress is live, `r.AdoptExisting(ctx, bankClient)` registers
the previous webhook and switches the bank to the relay. When the outcome of a first call
was not known and a second one is refused, the target stays registered. An application
that restores its URL can take the webhook back. Give it a relay key and
check `r.BankWebhookPointsHere(ctx, bankClient)` occasionally.

### Programs that pull their events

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

## Business API

`PreparePayment`, `CreateSalaryRegistry` and `SubmitSalaryRegistryBatch` take an
`Idempotency-Key`. Make one for each payment, registry or batch and store it before the call:
a repeat with the same key does not do the operation twice.

```go
key, err := business.NewIdempotencyKey()
if err != nil {
    return err
}
prepared, err := cli.PreparePayment(ctx, key, &business.PaymentRequest{
    SenderIBAN:  senderIBAN,
    Receiver:    business.PaymentReceiver{IBAN: iban, EDRPOU: edrpou, Name: name},
    Amount:      1500_00, // in kopiykas
    Currency:    "980",
    Destination: "Payment under contract 42",
})
if err != nil {
    return err // monobank.MayHaveBeenDone: repeat with the same key
}
fmt.Println(prepared.ID) // then PaymentState; people of the company sign the payment
```

- An empty key is `ErrIdempotencyKeyRequired`: without a key the bank would make a second
  payment. For salary registries the key is a UUID.
- Values outside the specification are `ErrInvalidRequest`, and nothing is sent: an IBAN of
  another form, a tax number that is not 10 digits, control characters, a receiver's code and
  name in each other's place.
- Bank support advises against line breaks in the purpose of a payment.
- A payment to a person without a tax number, by an identity document, cannot be prepared for
  now; the bank plans to add it (monobank staff, December 2026).
- **Statement.** Store operations by `ID`, which is unique across all accounts of the company, and
  update their `Status`. `Time` does not change when a `PENDING` operation becomes `DONE` or
  `DECLINED`, so read a period that had pending operations again.
- **Reversals.** A reversal is an operation of its own with `Reverse`, and the first one does not
  change. One made by another bank comes as an incoming operation. Do not look for the pair by the
  form of the `ID` (monobank staff, December 2026).
- `Statement` for more than 31 days is sent as it is: the specification names no limit. This
  is not checked against the live API.

### Payment webhooks

The bank first gets a token from your address (`TokenURL`), then sends the events with it.
Both handlers are in the SDK:

```go
tokens, err := business.NewTokenHandler(business.TokenHandlerOptions{
    // The same texts that you give to SaveWebhook. TokenSecret: at least 32 bytes.
    Credentials: []business.TokenCredentials{{Login: login, TokenSecret: tokenSecret}},
    OnError:     onError,
})
if err != nil {
    return err
}
h, err := business.NewWebhookHandler(business.WebhookHandlerOptions{
    SigningSecrets: []string{signingSecret},
    Tokens:         tokens.Tokens,
    OnEvent: func(ctx context.Context, e *business.WebhookEvent) error {
        return queue.Add(ctx, e) // yours; the bank waits 15 s for the answer
    },
    OnUnparsed: func(ctx context.Context, u *business.UnparsedWebhook) error {
        return queue.AddRaw(ctx, u.DedupKey(), u.Body) // signed, but the SDK cannot read it
    },
    OnError: onError,
})
if err != nil {
    return err
}
http.Handle("/monobank/token", tokens)
http.Handle("/monobank/payments", h)
```

- **The order.** Start both handlers first, then call `SaveWebhook`: the bank asks for a token
  while that call runs. Both addresses are `https` and do not redirect.
- **When money has come.** Only when `Type` is `payment.incoming`, `Payment.Status` is `DONE`
  and `Payment.Reverse` is `false`. Take the amount from `Payment.AmountMoney()`: here the bank
  sends hryvnias as a decimal and the direction in `Type`, while a statement has kopiykas with
  a sign. A transfer between accounts of one company gives two events. The bank's answer about
  `reverse` was not clear, so handle reversals separately.
- **Repeats.** After a timeout, a 3xx, 408, 429 or 5xx the bank tries up to five times, four
  minutes apart (bank support, 2026-12-24; the specification promises neither number). After
  another 4xx the event does not come again and is only in the statement. Repeats are skipped
  as in [Webhooks](#webhooks); with several instances use `DedupClaim` or `DedupToken`.
- **Clocks.** Keep them synchronised: an event whose time is over 300 s away from the server's
  is not accepted, and tokens are computed from the time. For the same reason a token stays
  valid after a restart and on other instances.
- **Replacing the secret** takes four steps, so that no event is lost: see "Replacing the
  secret" in the godoc of
  [`TokenHandler`](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business#TokenHandler).
- **A token endpoint of your own**: give `Tokens` a function that returns all its tokens that
  have not expired.

[`examples/business-webhook`](examples/business-webhook) is a whole server.

## Corporate API

- **Access.** `Auth` makes a request, the client approves it by the link, and `CheckAuth`
  returns no error from then on; while the client has not decided,
  `corporate.IsAuthPending(err)` is true. Store the whole `RequestID`: the calls for this
  client need it.
- **The end of an access.** Access lasts 90 days. Watch `ValidUntil` of `CheckAuthStatus` or
  `ExpiresAt` of the grants. After a 401 for which `corporate.AuthReasonOf(err)` is
  `corporate.AuthReasonAccessPeriodExpired`, stop the requests for this client and ask for access
  again; the SDK does not repeat them. With many clients spread the requests over time.
- **All accesses.** `for grant, err := range cli.GrantsIter(ctx)` reads them and keeps to the
  bank's limit of 10 requests a minute by itself; `Grants` gives one page. When a grant cannot
  be read, the iterator yields `corporate.ErrGrantsUnreadable` with a `*monobank.RowError` and
  goes on; an error without a `RowError` ends it. An access has no end only when `ExpiresAt` is
  nil. When it is not nil but `IsZero()`, the end is not known, and `ExpiresAtText` has the text
  the bank sent, if any. For `RevokeGrant` you need the full `RequestID`: the list shows only a
  part.
- **monoID.** For an access with `auth.PermMonoID`, `cli.MonoID` returns the client's data. The
  bank approves this permission separately; without it the error is
  `corporate.ErrNoMonoIDData`. Keep the JSON of `MonoIDInfo` out of logs.
- **monoКЕП.** `SignatureCreate`, `SignatureStatus` and `SignatureCancel` sign documents in the
  app. `IsSigned` repeats what the bank says and is false when a signer has no `tin` or no
  `signature`; the SDK does not check the signature itself. For `CallbackURL` mount
  `corporate.NewSignatureCallbackHandler` on a path of its own with a random part. The callback
  carries no signature (monobank staff, 2026-12-14), so the handler gives only the `requestId`:
  ignore ids that are not yours, and read `SignatureStatus` before you act. It may not come, so
  poll too, for up to 72 hours.
- **The company's webhook.** `corporate.NewBankRequestHandler` checks the signature and gives
  the raw body to `OnRequest`. It skips repeats as `webhook.Handler` does.
- **The company's name.** `Rename` makes a request, `RenameCancel` withdraws it. Read
  `RenameRequest.Status` also without an error: an unknown status may be a refusal. When the
  error says that the change may have been requested, look at `cli.GetSettings`.

## Open Banking

The bank knows you by a client certificate, so a problem with it comes as a TLS error and not
as a 401. The way to the data: `CreateConsent`, `StartConsentAuthorisation`, the customer
approves, then `Accounts`, `Balances` and `Transactions`.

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

## What every client does

`personal`, `corporate`, `business`, `acquiring`, `openbanking` and `bank` share one HTTP
client, `monobank.Client`, and take its options. `installment` and `jar` have clients of their
own with some options of the same names.

### Retries

A request that is safe to repeat is tried up to 3 times: after a 429 or a 5xx (but 501 and
505), with a pause of up to 0.5 s that doubles and has a random part, or as long as
`Retry-After` asks, up to 30 s.

- `WithRetry(attempts, base, max)` changes the numbers and `WithRetry(1, 0, 0)` turns retries
  off, for example when your own `*http.Client` already retries.
- `POST` and `PATCH` are repeated only with an `Idempotency-Key`, or with
  `WithUnsafeRetries(true)`. Calls that move money, create something that can be paid or
  request a consent are sent once with that option too. A few `POST`s that only read are
  repeated as reads: `personal.Client.PaymentStatus`,
  `corporate.Client.RegistrationStatus`, `business.Client.SearchSalaryRegistryRecipients`,
  `openbanking.Client.TestCertificateStatus` and `jar.Client.ByShortID`.
- After a failure of the network only reads and requests with an `Idempotency-Key` are
  repeated, and a few deletes where a repeat is clear (`monobank.WithRetry` names them). A
  request that got no connection was not sent, so any is repeated; for a write this needs the
  standard `*http.Transport`.
- `installment` repeats only the calls that read.

An attempt has 60 s, of them 10 s to connect, so a call with retries can take longer: give
the context a deadline.

### Rate limits

`/personal/client-info` and `/personal/statement` allow one request in 60 seconds, and the
statement's limit counts per token, not per account (monobank support, December 2026). The
default retries do not wait that long: a `Retry-After` of over 30 s ends them, and
`APIError.RetryAfter` has it. To stay within the limit, set a limiter:

```go
limiter := monobank.NewLimiter(time.Minute, 1) // one request in 60 s
cli := personal.New(token, monobank.WithRateLimiter(limiter))
```

- Every attempt takes a token from the limiter, retries included. If the bank keeps answering
  503, a call with this limiter takes 2 to 3 minutes: set a deadline. Calls wait in the order
  they came, and one that would wait past its deadline fails at once.
- Use one limiter per token for all its statements. A range statement pauses between its own
  requests by itself (60 s, `WithStatementPacing`), but knows nothing of other calls.
- `KeyedLimiter` has a limit per key. The clients set a default key: `personal` one for all
  statements and one for each payment route, `openbanking` the consent id. A key of your own
  (`monobank.WithLimiterKey`) wins, so when one `KeyedLimiter` serves several tokens, give a
  key per token. In a long-running service give it an `idleTTL` of about ten intervals, and
  call `Client.Close` or `KeyedLimiter.Stop` at the end.
- A `*rate.Limiter` of `golang.org/x/time/rate` fits too.

> Too many requests may bring a `403` with an HTML page instead of JSON: the bank's network
> has blocked the address for about a day. `APIError.IsEdgeBlock()` is then true: do not
> repeat. The bank does not document this, the
> [community docs](https://github.com/andrew-demb/monobank-api-community-docs) do.

### Structured errors

```go
_, err := cli.ClientInfo(ctx)
switch {
case errors.Is(err, monobank.ErrUnauthorized): // 401: the token is not valid
case errors.Is(err, monobank.ErrForbidden): // 403: no permission for this
case errors.Is(err, monobank.ErrNotFound): // 404
case errors.Is(err, monobank.ErrTooManyRequests): // 429
}
if apiErr, ok := errors.AsType[*monobank.APIError](err); ok {
    log.Print(apiErr.StatusCode, " ", apiErr.ErrorDescription, " ", apiErr.TraceID)
}
```

- **Was it done?** After an error of a call that changes something, ask
  `monobank.MayHaveBeenDone(err)`. `true` means that the bank may have done it: the answer was
  lost or cannot be used, a 408, a 5xx, or a 400 after an attempt whose answer was lost. Look
  for the payment before you repeat. `monobank.NotSent(err)` is `true` when the request
  certainly did not reach the bank; `false` means "sent, or not known". Ask them of the error
  that the method returned, not of an `*APIError` taken out of it.
- **A list with a row that cannot be read** comes without that row and with an error that
  holds a `*monobank.RowError`. An iterator goes on after it, so `continue` reads the rest;
  the totals are then not complete.
- **A 200 can be an error**: when it has an `errCode`, an `errorCode` or an
  `errorDescription`, or lacks a field that the call needs (`monobank.ErrEmptyResponse`). If
  the id of what was made is known, the result comes with the error.
- `APIError.IsVPNBlocked()` is a refusal because of a VPN or a proxy. Give
  `APIError.TraceID` to the bank's support. The text of an error has neither the body nor the
  values in the path.
- Open Banking sends a list of messages: `openbanking.Messages(err)`. Check for
  `*openbanking.AcceptedError` first: the bank accepted the request, and only the answer is
  not complete, so do not repeat the call.
- `installment` has an `installment.APIError` of its own, with `Message`, `TraceID`,
  `RetryAfter` and `Route`.
- An empty or blank id, and many values outside the limits of the specification, are refused
  before anything is sent. The godoc of each package lists its errors.

### Masking tokens and personal data

Types with a token, a key or personal data print masked, with `slog` and with any verb of
`fmt`:

```go
slog.Info("auth", "creds", auth.NewPersonal(token)) // creds=auth.Personal{token:***}
fmt.Println(account) // {id:*** … iban:UA***6001 cardMasks:[****1234] …}
```

An IBAN and a card number keep their last 4 characters or less, a name its first letter or
less, and of free text only whether it is set is shown. Amounts, statuses and payment ids stay
readable. The mask does not cover:

- `json.Marshal`, since the JSON is what goes to the bank. So a JSON handler of `slog` masks a
  value passed to it directly, but not one in a struct, a slice or a map of your own;
- a field you log by itself, such as `account.IBAN`, and an unexported field of your struct;
- debuggers, `go-spew` and `GODEBUG=http2debug=1`, which logs request headers with the token:
  use that only with a test token.

Check a pointer for nil before you give it to `slog`. The whole list is in the
["Masking"](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2#hdr-Masking)
section of the godoc.

### Client options

| Option | What it does |
|---|---|
| `WithHTTPClient`, `WithHTTPDoer` | your own client, with its own timeout. For another timeout only: `WithHTTPClient(&http.Client{Timeout: d})` |
| `WithRoundTripper` | a layer around the transport, for tracing for example |
| `WithRequestHook`, `WithResponseHook` | a function for every attempt. To add one to those that are there: `Client.ChainRequestHook`, `Client.ChainResponseHook` |
| `WithLogger` | a `*slog.Logger` for requests |
| `WithMaxResponseSize` | the largest answer, 64 MiB by default; a longer one is `ErrResponseTooLarge` |
| `WithUserAgentPrefix("acme/1.2.3")` | your application in the `User-Agent`, so that the bank's support can find its requests. Latin letters only, and nothing secret: the bank sees it. `WithUserAgent` replaces the whole value |
| `WithBaseURL` | another address, for tests or a reverse proxy. A path in it is put before the path of every request; the corporate signature covers the path without it |
| `WithInsecureBaseURL(true)` | allows an `http://` address that is not localhost. Without it such a client returns `ErrInsecureBaseURL`, because the token would go unencrypted |
| `acquiring.WithCMS(name, version)` | the headers of a CMS module |

`http://` addresses for callbacks have switches of the same kind:
`installment.WithInsecureResultCallback` and `AllowInsecureCallback` of `corporate`.

## Amounts, currencies and MCC

```go
m := money.New(125_50, currency.UAH)             // from kopiykas: 125.50 UAH
p, err := money.ParseMajor("0.10", currency.UAH) // from a text, without float64
if err != nil {
    return err
}
sum, err := m.Add(p) // an error for two currencies and for an overflow
if err != nil {
    return err
}
fmt.Println(sum, sum.Minor)            // 125.60 UAH 12560
fmt.Println(mcc.Code(5411).Category()) // Groceries
```

- `Money` keeps an integer in the smallest units and knows how many digits its currency has: 2
  for the hryvnia, 0 for the yen, 3 for the Kuwaiti dinar. In JSON it is that integer.
- `ParseMajor` refuses digits that the currency does not have: `"1.505"` in hryvnias is an
  error, `"1.500"` is 1.50. The dot is always the decimal point.
- `money.UAH(125.50)` takes hryvnias, `m.Major()` gives them back as `float64`, for showing only.
- `currency.Parse` reads `"UAH"` and `"980"`. Codes withdrawn since 2017 that old statements
  have are known too, `HRK` and `BGN` among them.
- A row of a statement names only the currency of the operation. Call
  `tx.SetAccountCurrency(account.Currency)` before you add up amounts.
- `bank.Rates.Convert` converts by the bank's rate of the pair, or through the hryvnia, which is
  an estimate. Without a rate the error is `bank.ErrNoRate`.

## Paginators

```go
for tx, err := range cli.TransactionsRangeIter(ctx, account.AccountID, from, to) {
    if _, ok := errors.AsType[*monobank.RowError](err); ok {
        log.Print(err) // one row cannot be read; the totals are not complete
        continue
    }
    if err != nil {
        return err
    }
    tx.SetAccountCurrency(account.Currency)
    fmt.Println(tx.Time, tx.Amount, tx.MCCCode().Category())
}
```

`break` and the end of the context stop further requests.

| Method | What it reads |
|---|---|
| `personal.Client.TransactionsRangeIter` | a statement for any period, the newest first, in windows of 31 days with a pause of 60 s between requests. A zero `to` means until now |
| `corporate.Client.TransactionsRangeIter` | the same without pauses: the corporate specification sets no limit |
| `business.Client.StatementAll` | a statement, the oldest first |
| `business.Client.ContactsAll`, `business.Client.SearchContactsAll` | salary contacts |
| `corporate.Client.GrantsIter` | the accesses that clients gave to the company |
| `openbanking.Client.TransactionsAll` | a statement: on every page the booked entries, then the pending ones |
| `acquiring.Client.SubscriptionListAll`, `acquiring.Client.SubscriptionPaymentsAll` | subscriptions and their charges. Do not change subscriptions inside the loop: the list moves, and some are missed. Collect the ids first |

One second with 500 rows or more cannot be read whole: `bank.ErrStatementOverflow`, and
`business.ErrStatementOverflow` in `business`.

## Tests without the bank

```go
func TestBalance(t *testing.T) {
    srv := monobanktest.NewServer(t)
    srv.WithClientInfo(&bank.ClientInfo{ID: "c1", Name: "Test"})
    cli := personal.New("token", srv.Option())

    info, err := cli.ClientInfo(t.Context())
    if err != nil || info.Name != "Test" {
        t.Fatal(info, err)
    }
}
```

The server answers client-info, statements, rates and payments, and any route with
`srv.Handle`. For webhooks there are signers with a key of their own:

```go
signer := monobanktest.NewAcquiringWebhookSigner(t)
srv := monobanktest.NewServer(t).WithAcquiringPubKey(signer)
h, err := acquiring.NewWebhookHandler(t.Context(), acquiring.WebhookHandlerOptions{
    Keys: acquiring.New("token", srv.Option()), OnEvent: onInvoice, OnError: onError,
})
if err != nil {
    t.Fatal(err)
}
body := signer.MarshalBody(t, &acquiring.InvoiceStatusResponse{
    InvoiceID: "p2_x", Status: acquiring.InvoiceSuccess,
    Amount: money.UAH(100), Currency: currency.UAH,
})
rec := httptest.NewRecorder()
h.ServeHTTP(rec, signer.Request(t, "POST", "/webhook", body))
```

`monobanktest.NewPersonalWebhookSigner` signs personal and corporate events and can itself be
the handler's `Keys`. `monobanktest.NewBusinessWebhookSigner` and
`monobanktest.BusinessTokenRequest` are for corp-api.

## Tracing and reports

### OpenTelemetry

```go
import (
    "go.opentelemetry.io/otel"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/otelmonobank"
    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

cli := personal.New(token, otelmonobank.WithTracer(otel.Tracer("my-app")))
```

Every HTTP call (retries included) becomes its own span with attributes
`http.method`, `http.url`, `http.target`, `http.status_code`. The span kind is `Client`; the
status is `Error` for a transport failure and an HTTP status of 400 and above, and otherwise
unset (also for a refusal of the bank with an `errCode` in a 200, which the call itself
returns). Lives in a separate sub-module so OTel doesn't get pulled into projects that don't
use it.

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
`null` does not count. A `ccy` in a webhook that is no currency code gives no report.
The look reads the body again: about 10 ms for a statement of 500 rows.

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

## Documentation

- [pkg.go.dev](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2): every package,
  type and function.
- [`ARCHITECTURE.md`](ARCHITECTURE.md): how the SDK is built.
- [`CHANGELOG.md`](CHANGELOG.md): what changed in each release.
- [`CONTRIBUTING.md`](CONTRIBUTING.md): how to send a pull request.
- [`SECURITY.md`](SECURITY.md): how to report a vulnerability privately.

## Compatibility

The root module and `otelmonobank` need Go 1.26 or newer, `laravelmonobank` needs Go 1.27. CI
tests the first two on Go 1.26 and 1.27 with the race detector.

## Relation to vtopc/go-monobank

The SDK began as a fork of [vtopc/go-monobank](https://github.com/vtopc/go-monobank), which is a
thin layer over the personal and corporate APIs on purpose. If that is all you need, take it.

## License

MIT, see [LICENSE](LICENSE). It keeps the copyright notice of vtopc/go-monobank.
