package monobank

import (
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/acquiringopt"
)

// init installs the accessors, since package acquiringopt cannot import
// this package to reach Client itself.
func init() { //nolint:gochecknoinits // see above
	acquiringopt.Of = func(client any) *acquiringopt.Settings {
		return &client.(*Client).acquiring
	}
	acquiringopt.AddLogAttr = func(client any, attr slog.Attr) {
		c := client.(*Client)
		if c.logger != nil {
			c.logger = c.logger.With(attr)
		}
	}
}
