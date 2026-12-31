---
name: monobank
description: Build, test or review Go integrations using the unofficial go-monobank-sdk/v2 for Ukrainian monobank APIs. Use for personal statements, jars, corporate access, business accounts, acquiring payments, installment orders, Open Banking, webhook verification, money and rate limits in Go.
---

# monobank for Go

Use the unofficial Go SDK at `github.com/OlexiyOdarchuk/go-monobank-sdk/v2`.
Check the consuming project's version with
`go list -m github.com/OlexiyOdarchuk/go-monobank-sdk/v2`. Confirm signatures with
`go doc github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal.Client` or the
corresponding package. The [online reference](https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2)
may describe a newer release.

## Choose the client

| Task | Start with | Credential |
| --- | --- | --- |
| Exchange rates | `bank.New`, `bank.Client.Rates` | None |
| Public fundraiser | `jar.New`, `jar.Client.ByShortID`, `jar.Client.ByLongID` | None |
| Donations into a jar as they come | `webhook.NewHandler`; a program without the token: `webhook/relay` | Personal token of the owner |
| My accounts and transactions | `personal.New`, `personal.Client.ClientInfo` | Personal token |
| Access granted by customers, monoKEP | `auth.NewCorpAuthMaker`, `corporate.New`, `corporate.Client.Auth` | Company signing key and customer approval |
| Legal entity's own accounts and payroll | `business.New`, `business.Client.Accounts` | Business token |
| Card checkout | `acquiring.New`, `acquiring.Client.CreateInvoice` | Merchant token |
| Покупка частинами | `installment.New`, `installment.Client.CreateOrder` | Store ID and secret |
| Open Banking consent | `openbanking.NewMTLS`, `openbanking.Client.ConsentStatus` | Client certificate and key |

Build clients once per credential and environment. Check constructor errors where returned.
Pass the caller's context into I/O. Keep tokens, keys and sensitive paths out of code,
logs and fixtures. JSON carries real field values even when formatting a model masks them.
Handle unknown status strings without treating them as success.

## Before writing code

- [Personal data, statements and jars](references/personal.md) covers pagination, account
  currency and public lookups. Never infer a complete statement from a full page.
- [Money](references/money.md) covers integer amounts and conversions. Keep a total per currency.
- [Failures and quotas](references/limits.md) covers retries, ambiguous writes and throttling.
  Check payment state before considering another attempt.
- [Payments and webhooks](references/webhooks.md) covers checkout, signature verification,
  duplicate deliveries and business payment webhooks. Never fulfill an order based on a redirect alone.
- [Open Banking](references/openbanking.md) covers test certificates, consents, statements and
  accepted requests with an unusable answer.

## Test without bank access

Use `monobanktest.NewServer` and pass `monobanktest.Server.Option` to clients that
accept shared options. Register other routes with `monobanktest.Server.Handle`.
The references contain complete Go tests. Save each as a separate file ending in
`_test.go` in an empty package directory inside the project, then run `go test -race .`
there. For a narrow unit test, define a consumer interface with just the methods used.
The SDK's full API interfaces can grow between versions.
