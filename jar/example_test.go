package jar_test

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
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

func ExampleParseShareLink() {
	id, err := jar.ParseShareLink("https://send.monobank.ua/jar/AAAAAAAAAA?a=500")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(id)
	// Output: AAAAAAAAAA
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

// PayLink builds the link of a charity event: a donation of 500 UAH or
// more gets a ticket, and the participant's code in the comment tells the
// donation of one participant from another. The jar id here is made up;
// take the real one from the share link of the fundraiser's jar.
//
// A jar is for fundraising. Taking payment for goods or services on a jar
// is not an official way to accept payments, and accepting payments is
// regulated by the National Bank of Ukraine; to sell, use the acquiring
// package.
func ExamplePayLink() {
	// A random lowercase code from an alphabet without lookalikes is easy
	// to retype. Store it with the participant, then find it in the comment
	// of the donation without regard to case.
	link, err := jar.PayLink("ExampleJar01", money.New(500_00, currency.UAH), "k7qf3m9t")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(link)

	// A refused argument gives no link: an amount in another currency, say.
	_, err = jar.PayLink("ExampleJar01", money.New(500_00, currency.USD), "k7qf3m9t")
	fmt.Println(errors.Is(err, jar.ErrInvalidPayLink))
	// Output:
	// https://send.monobank.ua/jar/ExampleJar01?a=500&t=%6B%37%71%66%33%6D%39%74
	// true
}
