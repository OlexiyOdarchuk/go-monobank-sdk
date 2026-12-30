package installment_test

import (
	"os"
	"strings"
	"testing"
)

// Check the live tests without compiling or calling them. The opt-in must
// come before reading credentials or doing any work with the QR code.
func TestQRCartIntegrationOptIn(t *testing.T) {
	src, err := os.ReadFile("integration_test.go")
	if err != nil {
		t.Fatal(err)
	}
	code := strings.Join(strings.Fields(string(src)), " ")
	const guard = `func liveCartQRID(t *testing.T) string { t.Helper() if os.Getenv("MONO_ALLOW_QR_CART") != "yes-create-and-cancel-qr-carts" { t.Skip(`
	if !strings.Contains(code, guard) {
		t.Error("liveCartQRID must skip unless the exact opt-in was given")
	}
	for _, name := range []string{"TestIntegration_QRCart", "TestIntegration_CancelQRCart_noCart"} {
		_, body, found := strings.Cut(code, "func "+name+"(t *testing.T) { ")
		if !found || !strings.HasPrefix(body, "qrID := liveCartQRID(t) ") {
			t.Errorf("%s must obtain its QR code through the live cart opt-in first", name)
		}
	}
}
