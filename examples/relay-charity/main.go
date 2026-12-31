// Command relay-charity registers the ticket desk of a charity event with
// a webhook relay, using the same client as for the bank.
//
// The organizer runs the relay and issues a relay key whose scope is
// credits to the event's jar: that is the program in the directory owner. The desk's receiver has to be running: the
// relay sends it a GET, which it must answer with 200. It verifies events
// with the key from the bank (bank.New()), not from the relay.
//
//	RELAY_URL       the origin of the relay's API, https://relay.example
//	RELAY_KEY       the relay key, never a bank token
//	TICKET_WEBHOOK  the https URL of the desk's receiver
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
	if err != nil || u.Scheme != "https" || u.Host == "" {
		log.Fatal("RELAY_URL must be an https origin")
	}
	if !strings.HasPrefix(key, "mrk_") || hook == "" {
		log.Fatal("set RELAY_KEY to a relay key and TICKET_WEBHOOK to the receiver's URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c := personal.New(key, monobank.WithBaseURL(origin))
	defer c.Close()
	if err := c.SetWebHook(ctx, hook); err != nil {
		log.Fatalf("register the ticket desk: %v", err)
	}
	info, err := c.ClientInfo(ctx)
	if err != nil {
		log.Fatalf("read the registration back: %v", err)
	}
	if info.WebHookURL != hook {
		log.Fatal("the relay has another webhook for this key")
	}
	fmt.Println("The ticket desk is registered. After the event, DeleteWebHook(ctx) removes it.")
}
