package installment_test

import (
	"context"
	"log"
	"os"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// The bank may send the guarantee letter as a signed envelope rather
// than a PDF. ExtractPDF gives a file a PDF viewer opens; keep the
// original letter if you need the signature.
func ExampleExtractPDF() {
	cli, err := installment.New(
		os.Getenv("CHAST_STORE_ID"),
		os.Getenv("CHAST_SECRET"),
	)
	if err != nil {
		log.Fatal(err)
	}

	letter, err := cli.GuaranteeLetterPDF(context.Background(), &installment.OrderDataRequest{
		OrderID: "fa4a8249-336e-4e6d-9b85-79bc8be62377",
	})
	if err != nil {
		log.Fatal(err)
	}
	pdf, err := installment.ExtractPDF(letter)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("letter.pdf", pdf, 0o600); err != nil {
		log.Fatal(err)
	}
}
