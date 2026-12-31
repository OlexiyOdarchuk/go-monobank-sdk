package corporate_test

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
)

func ExampleNew() {
	pem, err := os.ReadFile("priv.pem")
	if err != nil {
		log.Fatal(err)
	}
	maker, err := auth.NewCorpAuthMaker(pem)
	if err != nil {
		log.Fatal(err)
	}

	cli, err := corporate.New(maker)
	if err != nil {
		log.Fatal(err)
	}
	_ = cli
}

func ExampleClient_Auth() {
	pem, err := os.ReadFile("priv.pem")
	if err != nil {
		log.Fatal(err)
	}
	maker, err := auth.NewCorpAuthMaker(pem)
	if err != nil {
		log.Fatal(err)
	}
	cli, err := corporate.New(maker)
	if err != nil {
		log.Fatal(err)
	}

	// Ask the bank to start a client-data access flow. The client opens
	// AcceptURL in mono's app and approves; meanwhile we poll CheckAuth.
	// An empty callback URL means no X-Callback: polling only.
	tok, err := cli.Auth(context.Background(), "", auth.PermSt, auth.PermPI)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("Show this URL/QR to the client:", tok.AcceptURL)

	for {
		err := cli.CheckAuth(context.Background(), tok.RequestID)
		if err == nil {
			break // approved
		}
		if corporate.IsAuthPending(err) { // 401: not approved yet
			time.Sleep(5 * time.Second)
			continue
		}
		log.Fatal(err)
	}

	info, err := cli.ClientInfo(context.Background(), tok.RequestID)
	if err != nil {
		log.Fatal(err)
	}
	// Printed as a whole, the answer is masked.
	fmt.Println("Client:", info)
}

func ExampleClient_SignatureCreate() {
	pem, err := os.ReadFile("priv.pem")
	if err != nil {
		log.Fatal(err)
	}
	maker, err := auth.NewCorpAuthMaker(pem)
	if err != nil {
		log.Fatal(err)
	}
	cli, err := corporate.New(maker)
	if err != nil {
		log.Fatal(err)
	}

	// Hash is the DSTU 7564 (Kupyna-256) digest of the document, in hex:
	// 64 digits, 256 bits. The value below is the example from the spec,
	// not the digest of a real document; compute your own. HashType is
	// set because the bank reads an omitted one as Gost, which the spec
	// calls outdated.
	resp, err := cli.SignatureCreate(context.Background(), &corporate.SignatureCreateRequest{
		Documents: []corporate.Document{{
			Name:     "Договір на поставку товарів",
			Hash:     "DE50349D679C55142B182DF0145D0B6EF6EF9879FB79B23D5D598CEB2E50643A",
			HashType: corporate.HashDstu256,
			Type:     corporate.DocTypePDF,
			Link:     "https://yourapp.example.com/agreement.pdf",
		}},
		// Serve it with corporate.NewSignatureCallbackHandler. The last
		// segment is random.
		CallbackURL: "https://yourapp.example.com/sign-cb/some_random_data_for_security",
	})
	if err != nil {
		log.Fatal(err)
	}
	// resp.Deeplink opens the signing flow in mono's mobile app.
	fmt.Println("Sign here:", resp.Deeplink)
	fmt.Println("Poll status with:", resp.RequestID)
}
