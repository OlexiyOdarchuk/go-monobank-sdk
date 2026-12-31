package bank

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
)

// ratesAnswer decodes [Rates] row by row. The check is not in Rates: that type
// also decodes what callers store.
type ratesAnswer struct {
	rows    Rates // nil only if no array came
	lost    []rowerr.Lost
	dropped []lenient.Left
}

// UnmarshalJSON fails only for what is no array.
func (a *ratesAnswer) UnmarshalJSON(data []byte) error {
	*a = ratesAnswer{}
	var raws []json.RawMessage
	if err := json.Unmarshal(data, &raws); err != nil || raws == nil {
		return err
	}
	a.rows = make(Rates, 0, len(raws))
	for i, raw := range raws {
		var rate Rate
		in := lenient.IntoRow(&rate, "currencyCodeA", "currencyCodeB")
		err := rowerr.NotObject(raw)
		if err == nil {
			err = in.UnmarshalJSON(raw)
		}
		if err != nil {
			a.lost = append(a.lost, rowerr.Lost{Index: i, Field: rowerr.FieldOf(err), Err: err})

			continue
		}
		a.rows = append(a.rows, rate)
		for _, f := range in.Dropped() {
			a.dropped = append(a.dropped, lenient.Left{Path: append([]string{"[]"}, f.Path...), Raw: f.Raw})
		}
	}

	return nil
}

func (a *ratesAnswer) lostRows() error {
	const prefix = "bank: some rates cannot be read: "

	return rowerr.New("", a.lost, prefix, func(l rowerr.Lost) error {
		return fmt.Errorf("%srow %d: %w", prefix, l.Index+1, l.Err)
	})
}

// LogValue and Format mask the answer, which has values that were left out.
func (ratesAnswer) LogValue() slog.Value { return slog.StringValue(redact.Mask) }

// Format prints the mask for every verb.
func (a ratesAnswer) Format(f fmt.State, verb rune) { redact.Format(f, verb, a.LogValue()) }

// Model and Dropped are for the reports of undocumented behaviour, see package
// undocopt.
func (a *ratesAnswer) Model() any { return &a.rows }

// Dropped are the optional fields that were left out.
func (a *ratesAnswer) Dropped() []lenient.Left { return a.dropped }
