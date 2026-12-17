// Command corporate demonstrates the full Corporate Open API access
// flow: bind the company's ECDSA key, request access on a client's
// behalf, wait for the client to approve, then fetch their ClientInfo
// using the granted request id.
//
// Usage:
//
//	MONO_CORP_KEY=/path/to/priv.pem [MONO_CALLBACK=https://yourapp/cb] \
//	  go run ./examples/corporate
//
// The flow:
//
//  1. NewCorpAuthMaker loads the PEM key and derives X-Key-Id.
//  2. corporate.Client.Auth(callbackURL, perms…) starts a request and
//     returns AcceptURL — show this to the client (QR code or redirect).
//  3. The client opens AcceptURL in their mono app and approves.
//  4. Mono sends a GET with X-Request-Id to your callback, if one was
//     given; this example polls CheckAuth either way.
//  5. With CheckAuth returning nil, call ClientInfo / Transactions with
//     the request id. SetWebHook takes none: the webhook is one per
//     company.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
)

func main() {
	keyPath := os.Getenv("MONO_CORP_KEY")
	callback := os.Getenv("MONO_CALLBACK") // optional
	if keyPath == "" {
		log.Fatal("MONO_CORP_KEY env var is required")
	}

	pemBytes, err := os.ReadFile(keyPath)
	if err != nil {
		log.Fatalf("read key: %v", err)
	}

	maker, err := auth.NewCorpAuthMaker(pemBytes)
	if err != nil {
		log.Fatalf("decode key: %v", err)
	}
	fmt.Printf("X-Key-Id: %s\n", maker.KeyID)

	cli, err := corporate.New(maker)
	if err != nil {
		log.Fatalf("client: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// 1. Start an access request.
	tok, err := cli.Auth(ctx, callback, auth.PermSt, auth.PermPI)
	if err != nil {
		safeErr := strings.ReplaceAll(err.Error(), "\n", "")
		safeErr = strings.ReplaceAll(safeErr, "\r", "")
		log.Fatalf("Auth: %s", safeErr)
	}
	fmt.Printf("Request ID: %s\n", tok.RequestID)
	fmt.Printf("Show this to the client: %s\n", tok.AcceptURL)

	// 2. Poll until the client approves (every 5 s, up to ctx deadline).
	fmt.Println("Polling /personal/auth/request until approval…")
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Fatalf("waiting: %v", ctx.Err())
		case <-tick.C:
		}

		err := cli.CheckAuth(ctx, tok.RequestID)
		if err == nil {
			fmt.Println("Approved!")
			break
		}
		if corporate.IsAuthPending(err) {
			// 401 "X-Request-Id unauthorized": keep polling.
			fmt.Print(".")
			continue
		}
		// The bank sends no notice when the client declines: this 401 is
		// the only sign of it, and the loop has to stop on it.
		if corporate.AuthReasonOf(err) == corporate.AuthReasonRejected {
			log.Fatal("the client declined access; create a new request")
		}
		safeErr := strings.ReplaceAll(err.Error(), "\n", "")
		safeErr = strings.ReplaceAll(safeErr, "\r", "")
		log.Fatalf("CheckAuth: %s", safeErr)
	}

	// 3. Fetch client data with the granted request id.
	info, err := cli.ClientInfo(ctx, tok.RequestID)
	if err != nil {
		safeErr := strings.ReplaceAll(err.Error(), "\n", "")
		safeErr = strings.ReplaceAll(safeErr, "\r", "")
		log.Fatalf("ClientInfo: %s", safeErr)
	}
	// ClientInfo prints masked: the customer's name keeps its first
	// letter.
	fmt.Printf("\nClient: %v\n", info)
	for _, a := range info.Accounts {
		// Without "s" or "f" the bank sends no balance; a zero Balance
		// would then not be real data.
		if !a.HasBalance {
			fmt.Printf("  %s %s\n", a.Type, maskIBAN(a.IBAN))
			continue
		}
		fmt.Printf("  %s %s · balance %s\n", a.Type, maskIBAN(a.IBAN), a.Balance.String())
	}
}

// maskIBAN keeps the country code and the last four characters: the
// account belongs to a customer, and this output can end up in a
// ticket or a log.
func maskIBAN(iban string) string {
	if len(iban) <= 6 {
		return "***"
	}
	return iban[:2] + "***" + iban[len(iban)-4:]
}
