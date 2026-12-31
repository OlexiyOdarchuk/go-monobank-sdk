// Command fundraiser shows how far a donation jar is from its goal and makes
// a link for one guest of a charity event: it opens the jar with the amount and
// the guest's code filled in. Put the same link into a QR code with any QR
// library to print it on a poster.
//
// Usage:
//
//	JAR_LINK=https://send.monobank.ua/jar/AAAAAAAAAA GUEST_CODE=k7qf3m9t \
//		go run ./examples/fundraiser
//
// The link is a convenience and no proof: a guest can change both fields.
// Confirm a donation by the event of the jar, see examples/webhook.
//
// A jar is for fundraising. Taking payment for goods or services on a jar is
// not an official way to accept payments; to sell, use the acquiring package.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// donation is what the ticket to the event asks for.
var donation = money.New(500_00, currency.UAH)

func main() {
	link, code := os.Getenv("JAR_LINK"), os.Getenv("GUEST_CODE")
	if link == "" || code == "" {
		log.Fatal("JAR_LINK and GUEST_CODE env vars are required")
	}
	shortID, err := jar.ParseShareLink(link)
	if err != nil {
		log.Fatal(err)
	}
	pay, err := jar.PayLink(shortID, donation, code)
	if err != nil {
		log.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cli, err := jar.New()
	if err != nil {
		log.Fatal(err)
	}
	// This lookup has the stricter limit: a real program stores LongJarID and
	// reads the balance with ByLongID from then on.
	short, err := cli.ByShortID(ctx, shortID)
	if err != nil {
		log.Fatal(err)
	}
	info, err := cli.ByLongID(ctx, short.LongJarID)
	if errors.Is(err, jar.ErrNotFound) {
		log.Fatal("there is no such jar")
	}
	if err != nil {
		log.Fatal(err)
	}

	fmt.Println(progress(info))
	fmt.Println("Donate:", pay)
}

// progress says what the jar has and what is left. It compares minor units:
// a share computed as a float is for showing only.
func progress(info *jar.Info) string {
	if info.Closed {
		return "The jar is closed."
	}
	if info.Goal <= 0 {
		return fmt.Sprintf("Raised %s.", info.Money())
	}
	if info.Amount >= info.Goal {
		return fmt.Sprintf("Raised %s, the goal of %s is reached.", info.Money(), info.GoalMoney())
	}
	left := money.New(info.Goal-info.Amount, info.Money().Code)

	return fmt.Sprintf("Raised %s of %s, %s to go.", info.Money(), info.GoalMoney(), left)
}
