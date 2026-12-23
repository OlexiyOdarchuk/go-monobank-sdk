package acquiring

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/asn1"
	"encoding/hex"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"
)

// The key, r and s are from RFC 6979, appendix A.2.5 (P-256, SHA-256).
// The messages are not JSON, so [SignMonoPayOrder] refuses them; the
// split between payload and request id checks that nothing is put
// between the two.
func TestSignMonoPayRFC6979(t *testing.T) {
	d, err := hex.DecodeString("C9AFA9D845BA75166B5C215767B1D6934E50C3DB36E89B127B8A622B120F6721")
	require.NoError(t, err)
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), d)
	require.NoError(t, err)

	for _, tt := range []struct{ payload, requestID, r, s string }{
		{
			"sample", "",
			"EFD48B2AACB6A8FD1140DD9CD45E81D69D2C877B56AAF991C34D0EA84EAF3716",
			"F7CB1C942D657C41D436C7A1B6E29F65F3E900DBB9AFF4064DC4AB2F843ACDA8",
		},
		{
			"sam", "ple",
			"EFD48B2AACB6A8FD1140DD9CD45E81D69D2C877B56AAF991C34D0EA84EAF3716",
			"F7CB1C942D657C41D436C7A1B6E29F65F3E900DBB9AFF4064DC4AB2F843ACDA8",
		},
		{
			"te", "st",
			"F1ABB023518351CD71D881567B1EA663ED3EFCF6C5132B354F28D3B0B7D38367",
			"019F4113742A2B14BD25926B49C649155F267E60D3814B4C0CC84250E46F0083",
		},
	} {
		der, err := signMonoPay(key, []byte(tt.payload), tt.requestID)
		require.NoError(t, err)

		var sig struct{ R, S *big.Int }
		rest, err := asn1.Unmarshal(der, &sig)
		require.NoError(t, err)
		require.Empty(t, rest)

		r, _ := new(big.Int).SetString(tt.r, 16)
		s, _ := new(big.Int).SetString(tt.s, 16)
		require.Zero(t, r.Cmp(sig.R), "r of %q+%q", tt.payload, tt.requestID)
		require.Zero(t, s.Cmp(sig.S), "s of %q+%q", tt.payload, tt.requestID)
	}
}
