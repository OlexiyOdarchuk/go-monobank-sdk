package undocumented

import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"

// NewReport wraps an internal report, as the SDK's hooks will.
func NewReport(r *undoc.Report) Report { return Report{r} }
