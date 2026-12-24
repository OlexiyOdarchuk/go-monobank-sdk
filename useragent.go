package monobank

import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/useragent"

// UserAgent returns the User-Agent the SDK uses by default, in every
// package that sends requests to the bank. To put your application's part
// in front of it use [WithUserAgentPrefix], which the jar and installment
// packages have too. Exported so you can keep the SDK's part in a value of
// your own for [WithUserAgent], in another place for example.
func UserAgent() string { return useragent.Default() }
