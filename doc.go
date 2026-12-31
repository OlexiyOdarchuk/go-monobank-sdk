// Package monobank is the base HTTP transport for every monobank API
// surface. It exposes the [Client] type, the [Option] type, and a set
// of constructors and options ([New], [WithHTTPClient], [WithHTTPDoer],
// [WithBaseURL], [WithRetry], [WithAuth], [WithRateLimiter],
// [WithStatementPacing], [WithUnsafeRetries], [WithLogger],
// [WithRequestHook], [WithResponseHook]), plus the shared error type [APIError] and
// sentinel errors keyed by HTTP status ([ErrUnauthorized],
// [ErrForbidden], [ErrNotFound], [ErrTooManyRequests]).
//
// Throttling: [NewLimiter] is a simple token bucket; [NewKeyedLimiter]
// gives per-key buckets for limits known to be per key, with optional
// TTL eviction; [WithLimiterKey] propagates the key through
// context.Context.
//
// Application code usually does not pull in this package directly,
// but rather the topical sub-packages built on top of it:
//
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth — the Authorizer
//     interface plus implementations for the personal token and the
//     corporate ECDSA signature.
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank — the bank's
//     public endpoints (currency rates, server key) and the shared
//     data model (ClientInfo, Account, Jar, Transaction).
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal — Personal
//     Open API (authorization via X-Token).
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate — Corporate
//     Open API (ECDSA signatures), including monoKEP.
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business — corp-api
//     (legal entities): payroll contacts and rosters, payments,
//     payslips.
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring — acquiring
//     (/api/merchant/*): invoices, holds, QR cash desks, tokenized
//     cards.
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment — "Покупка
//     частинами": orders, their states, returns and the callback handler.
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar — public jars by
//     a share link, and links that open one with an amount and a comment.
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking — Open
//     Banking (PSD2): account-access consents, account information and
//     payment initiation. Authenticated by a QWAC client certificate
//     (mTLS), not by a token.
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook — the server
//     side: signature verification, payload parser, a ready
//     http.Handler, and an in-memory deduper; webhook/relay passes the
//     events on to other programs.
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc — a typed ISO 18245
//     MCC enum with grouping into categories ([mcc.Code.Category]).
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency — a typed
//     ISO 4217 numeric currency code with its alpha-3 name.
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money — amounts in minor
//     units with their currency.
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest — a fake
//     server, builders and webhook signers for tests.
//   - github.com/OlexiyOdarchuk/go-monobank-sdk/v2/undocumented — what the
//     SDK does when the bank answers in a way its documentation does not
//     describe.
//
// The base client ([Client]) is already embedded in each sub-package:
// you don't construct it separately for routine code.
//
// The module needs Go 1.26. The package for Laravel Go,
// github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank, is a module of its
// own and needs Go 1.27.
//
// # Masking
//
// Types that hold a token, a key or personal data implement [log/slog.LogValuer]
// and [fmt.Formatter] with the same mask, so a value given to slog or printed
// with any verb of fmt is masked as a whole:
//
//   - Tokens, keys and secrets are not shown. A client shows its type and its
//     base address, and an acquiring one its mode too.
//   - An IBAN keeps its country code and its last 4 characters, a card number
//     its last 4, a name its first letter. A tax or document number, a CVV, an
//     expiry date and a card token become "***". Names, IBANs and
//     card masks in acquiring, and the counterparty of a payment event in
//     business, are hidden in full.
//   - Of free text (a purpose, a comment) only whether it is set is shown, of a
//     list often only its length. Amounts, statuses, currencies and the ids of
//     payments stay readable.
//   - A URL keeps its scheme, host and port. Where the address itself is
//     a secret, only whether it is set is shown.
//
// The godoc of a type's LogValue method has the details. What the mask does not
// do:
//
//   - [encoding/json.Marshal] of a request or a response is not masked: its JSON
//     is the wire format. So [log/slog.NewJSONHandler] masks a value given to
//     slog directly, but not one inside a struct, a slice or a map of your own.
//     Pass the value itself, and log the elements of a list one by one.
//   - fmt does not call methods on unexported fields, so a response in an
//     unexported field of your struct prints as it is. A client there does not
//     show its token or key, but its base address and User-Agent may print.
//   - A pointer to a plain slice, a map or a struct of your own that holds such
//     values prints unmasked with %s and %q when it is itself inside a struct,
//     a slice or a map. Use %v, or a named list type such as bank.Accounts.
//   - %p, and %w with a value that is not an error, never call Format.
//   - A field you log by itself, slog.String("iban", account.IBAN), is not masked.
//   - Tools that read fields by reflection, such as go-spew or a debugger, show
//     the values as they are, and with GODEBUG=http2debug=1 or 2 net/http logs the
//     headers of every HTTP/2 request, the token included. Use that only for local
//     debugging with a test token.
//   - A typed nil pointer to a response or a client given to slog logs the text of
//     a panic, because LogValue has a value receiver. Check the pointer first, log
//     the error alone, or pass fmt.Sprint(response), which gives "<nil>".
package monobank
