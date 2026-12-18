package undocumented_test

import (
	"log/slog"
	"os"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/undocumented"
)

// The application, not a library, configures the reports, once, in main.
func ExampleConfigure() {
	undocumented.Configure(undocumented.Config{
		Logger: slog.New(slog.NewJSONHandler(os.Stderr, nil)),
	})
}
