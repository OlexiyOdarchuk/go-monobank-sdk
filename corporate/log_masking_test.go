package corporate_test

import (
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/masktest"
)

func TestMaskedView(t *testing.T) {
	masktest.Run(t, []masktest.Case{
		{V: corporate.AuthOptions{SendIDs: []string{"jar/MARKone", "jar/MARKtwo"}, DisableDeeplink: true},
			Want: "{sendIds:2 disableDeeplink:true}"},
		// Masked before #464, less strictly.
		{V: corporate.RegistrationRequest{
			Pubkey: []byte("key"), Name: "ФMARKname", Description: "MARKdescription", ContactPerson: "ТMARKperson",
			Phone: "38067MARK67", Email: "MARKlocal@MARK.example", Logo: []byte("logo"),
		}, Want: "{pubkeyBytes:3 name:Ф******** descriptionSet:true contactPerson:Т********** phone:*** email:*** logoBytes:4}"},
	})
}
