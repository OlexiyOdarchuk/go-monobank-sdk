// Command rates prints the number of public exchange rates without a token.
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := bank.New()
	defer client.Close()
	rates, err := client.Rates(ctx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(len(rates))
}
