// Command relay-charity registers the ticket desk of a charity event.
// Run it after the desk's HTTPS receiver can answer GET with 200 and
// verify POST signatures using bank.New() against the bank itself.
// The organizer issues a relay key scoped to credits to the event jar.
// RELAY_URL is the relay API origin. Never supply a bank token here.
package main

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

func main() {
	origin, key, hook := os.Getenv("RELAY_URL"), os.Getenv("RELAY_KEY"), os.Getenv("TICKET_WEBHOOK")
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(key, "mrk_") || hook == "" {
		log.Fatal("Set RELAY_URL (HTTPS origin), RELAY_KEY and TICKET_WEBHOOK")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c := personal.New(key, monobank.WithBaseURL(origin))
	defer c.Close()
	if err := c.SetWebHook(ctx, hook); err != nil {
		log.Fatal("Ticket desk registration failed")
	}
	info, err := c.ClientInfo(ctx)
	if err != nil || info.WebHookURL != hook {
		log.Fatal("Could not confirm the ticket desk webhook")
	}
	fmt.Println("Ticket desk registered. Clear the slot with SetWebHook(ctx, \"\") after the event.")
}
