// Command jar демонструє публічний lookup банок (jars) monobank: повна
// інформація по longJarId (з URL віджета банки) та резолв коротких
// share-посилань send.monobank.ua/<clientId> у longJarId.
//
// Usage:
//
//	# знаючи longJarId з URL віджета:
//	LONG_JAR_ID=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA go run ./examples/jar
//
//	# або знаючи лише short clientId з send.monobank.ua/<id>:
//	JAR_CLIENT_ID=AAAAAAAAAA go run ./examples/jar
//
// The ids above are placeholders: use the ones from your own jar.
//
// Обидва endpoint-и публічні (без авторизації) і read-only. Ліміти на
// send.monobank.ua суворіші — для регулярних оновлень балансу кешуй
// longJarId і ходи лише в ByLongID.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

func main() {
	longID := os.Getenv("LONG_JAR_ID")
	shortID := os.Getenv("JAR_CLIENT_ID")
	if longID == "" && shortID == "" {
		log.Fatal("set LONG_JAR_ID and/or JAR_CLIENT_ID env var")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cli, err := jar.New()
	if err != nil {
		log.Fatal(err)
	}

	if shortID != "" {
		fmt.Println("## ByShortID (send.monobank.ua/api/handler)")
		short, err := cli.ByShortID(ctx, shortID)
		switch {
		case errors.Is(err, jar.ErrNotFound):
			log.Fatalf("jar with clientId=%q not found", shortID)
		case err != nil:
			log.Fatalf("ByShortID: %v", err)
		}
		fmt.Printf("  name:        %s\n", short.Name)
		fmt.Printf("  description: %s\n", short.Description)
		fmt.Printf("  amount/goal: %d / %d\n", short.JarAmount, short.JarGoal)
		fmt.Printf("  status:      %s (trusted=%v)\n", short.JarStatus, short.IsTrusted)
		fmt.Printf("  longJarId:   %s\n", short.LongJarID)
		// Резолвимо у longID, щоб далі показати ByLongID.
		if longID == "" && short.LongJarID != "" {
			longID = short.LongJarID
		}
		fmt.Println()
	}

	if longID == "" {
		return
	}

	fmt.Println("## ByLongID (/bank/jar/{longJarId})")
	info, err := cli.ByLongID(ctx, longID)
	switch {
	case errors.Is(err, jar.ErrNotFound):
		log.Fatalf("jar %q not found", longID)
	case err != nil:
		log.Fatalf("ByLongID: %v", err)
	}
	fmt.Printf("  jarId:     %s\n", info.JarID)
	fmt.Printf("  title:     %s\n", info.Title)
	fmt.Printf("  owner:     %s\n", info.OwnerName)
	fmt.Printf("  amount:    %d (minor units of ccy %d)\n", info.Amount, info.Currency)
	fmt.Printf("  goal:      %d\n", info.Goal)
	if info.Goal > 0 {
		// Display-only percentage — DO NOT use this float for
		// accounting or threshold checks. For accounting-grade
		// progress (e.g. "is the jar exactly 50% full") work with
		// integer minor units directly.
		fmt.Printf("  progress:  %.1f%%\n", float64(info.Amount)/float64(info.Goal)*100)
	}
}
