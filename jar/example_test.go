package jar_test

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

func ExampleClient_ByLongID() {
	cli, err := jar.New()
	if err != nil {
		log.Fatal(err)
	}

	info, err := cli.ByLongID(context.Background(), "5fX1aB7Y8z")
	if err != nil {
		if errors.Is(err, jar.ErrNotFound) {
			fmt.Println("банки не існує")
			return
		}
		log.Fatal(err)
	}
	fmt.Printf("%s — %s/%s\n", info.Title, info.Money(), info.GoalMoney())
}

// ByShortID returns short jar info plus a LongJarID — use ByLongID
// for subsequent reads because send.monobank.ua has stricter limits.
func ExampleClient_ByShortID() {
	cli, err := jar.New()
	if err != nil {
		log.Fatal(err)
	}

	short, err := cli.ByShortID(context.Background(), "abc123")
	if err != nil {
		// A clientId with no jar comes back as errCode 7014, which the
		// bank also uses for a temporary failure.
		var apiErr *jar.APIError
		if errors.As(err, &apiErr) && apiErr.ErrCode == "7014" {
			fmt.Println("банки немає або сервіс тимчасово недоступний")
			return
		}
		log.Fatal(err)
	}
	fmt.Printf("longJarId=%s\n", short.LongJarID)
}
