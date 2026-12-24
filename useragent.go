package monobank

import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/useragent"

// UserAgent returns the User-Agent the SDK uses by default, in every
// package that sends requests to the bank. Exported
// so you can compose your own value for [WithUserAgent] without
// losing the SDK portion:
//
//	cli := personal.New(token,
//	    monobank.WithUserAgent("myapp/1.2.3 "+monobank.UserAgent()),
//	)
//
// The clients of the jar and installment packages take only the
// application's part, in their own WithUserAgentPrefix.
func UserAgent() string { return useragent.Default() }
