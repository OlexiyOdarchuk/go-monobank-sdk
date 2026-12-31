package undoc_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// One report of the receivers is made at a time: what is seen meanwhile is
// dropped, and reported when it comes again.
func TestSighting_OneAtATime(t *testing.T) {
	fresh(t)
	entered, release := make(chan struct{}, 16), make(chan struct{})
	undoc.Configure(&undoc.Settings{Logger: slog.New(logHook{func() { entered <- struct{}{}; <-release }})})
	sights()["value"].Answered(200)
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("nothing was logged")
	}
	for _, name := range []string{"raw", "type", "unparsed"} {
		sights()[name].Answered(200)
	}
	close(release)
	undoc.WaitForReceivers()
	assert.Empty(t, entered, "dropped while the first was being made")
	assert.Equal(t, 1, undoc.StateForTests()[0], "warned")

	sights()["raw"].Answered(200)
	undoc.WaitForReceivers()
	assert.Len(t, entered, 1, "it came again")
}
