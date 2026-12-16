package corporate_test

import (
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
)

// A throwaway secp256k1 key, the same one the auth tests use.
const fmtTestKey = "-----BEGIN EC PRIVATE KEY-----\n" +
	"MHQCAQEEIP5DyqGW1yUD5YZRSzsvjT5I9M1utN9aYi3uWJgKhsvPoAcGBSuBBAAK\n" +
	"oUQDQgAEOX+BUepYysBoGR3l9ZsnIXNBm4FYD6m76rGPvbJnUD11xm/SQrOALZYC\n" +
	"s0VrWcLTP60Z1xeLw+NP+D+rUK5IsA==\n" +
	"-----END EC PRIVATE KEY-----\n"

func TestClientFormatHidesKey(t *testing.T) {
	block, _ := pem.Decode([]byte(fmtTestKey))
	require.NotNil(t, block)
	var sec1 struct {
		Version    int
		PrivateKey []byte
		Rest       asn1.RawValue `asn1:"optional"`
	}
	_, err := asn1.Unmarshal(block.Bytes, &sec1)
	require.NoError(t, err)
	d := new(big.Int).SetBytes(sec1.PrivateKey)
	hidden := []string{d.String(), d.Text(16), hex.EncodeToString(sec1.PrivateKey)}

	maker, err := auth.NewCorpAuthMaker([]byte(fmtTestKey))
	require.NoError(t, err)
	cli, err := corporate.New(maker)
	require.NoError(t, err)
	for _, v := range []any{cli, *cli, maker, *maker} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
			out := fmt.Sprintf(verb, v)
			for _, s := range hidden {
				if strings.Contains(out, s) {
					t.Errorf("%T %s contains the key: %s", v, verb, out)
				}
			}
		}
	}
}
