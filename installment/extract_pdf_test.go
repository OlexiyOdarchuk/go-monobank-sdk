package installment_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// The fixtures in testdata were made with OpenSSL and a throwaway
// self-signed P-256 key, which is not kept:
//
//	openssl cms -sign -nodetach -binary -outform DER ...          > letter-der.p7s
//	openssl cms -sign -nodetach -binary -stream -outform DER ...  > letter-ber.p7s
//	openssl cms -sign -binary -outform DER ...                    > letter-detached.p7s
//
// with -in letter.pdf. -stream gives BER: indefinite lengths and the
// PDF in 4096-byte OCTET STRING chunks.
func readFixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)

	return b
}

func TestExtractPDF_fixtures(t *testing.T) {
	pdf := readFixture(t, "letter.pdf")
	for _, name := range []string{"letter-der.p7s", "letter-ber.p7s"} {
		t.Run(name, func(t *testing.T) {
			got, err := installment.ExtractPDF(readFixture(t, name))
			require.NoError(t, err)
			assert.Equal(t, pdf, got)
		})
	}
}

func TestExtractPDF_plainPDFReturnedAsIs(t *testing.T) {
	pdf := readFixture(t, "letter.pdf")
	got, err := installment.ExtractPDF(pdf)
	require.NoError(t, err)
	assert.Equal(t, pdf, got)
}

func TestExtractPDF_detachedSignature(t *testing.T) {
	_, err := installment.ExtractPDF(readFixture(t, "letter-detached.p7s"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "detached")
}

func TestExtractPDF_truncated(t *testing.T) {
	for _, name := range []string{"letter-der.p7s", "letter-ber.p7s"} {
		b := readFixture(t, name)
		for _, n := range []int{1, 2, 10, 60, len(b) / 2, len(b) - 3, len(b) - 1} {
			_, err := installment.ExtractPDF(b[:n])
			assert.Errorf(t, err, "%s cut to %d bytes", name, n)
		}
	}
}

// tlv encodes one definite-length element.
func tlv(id byte, content ...[]byte) []byte {
	c := bytes.Join(content, nil)
	out := []byte{id}
	switch n := len(c); {
	case n < 0x80:
		out = append(out, byte(n))
	case n < 0x100:
		out = append(out, 0x81, byte(n))
	default:
		out = append(out, 0x82, byte(n>>8), byte(n))
	}

	return append(out, c...)
}

// indef encodes one indefinite-length element.
func indef(id byte, content ...[]byte) []byte {
	out := append([]byte{id, 0x80}, bytes.Join(content, nil)...)

	return append(out, 0, 0)
}

var (
	oidSignedData    = []byte{0x06, 0x09, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x07, 0x02}
	oidEnvelopedData = []byte{0x06, 0x09, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x07, 0x03}
	oidData          = []byte{0x06, 0x09, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x07, 0x01}
)

// envelope builds a ContentInfo with SignedData around the given
// encapContentInfo fields (after eContentType).
func envelope(contentType []byte, eContent ...[]byte) []byte {
	eci := append([]byte(nil), oidData...)
	eci = append(eci, bytes.Join(eContent, nil)...)

	return tlv(0x30, contentType, tlv(0xa0, tlv(0x30,
		tlv(0x02, []byte{1}),
		tlv(0x31),
		tlv(0x30, eci),
		tlv(0x31),
	)))
}

func TestExtractPDF_handBuilt(t *testing.T) {
	pdf := []byte("%PDF-1.7 tiny")
	ok := map[string][]byte{
		"DER": envelope(oidSignedData, tlv(0xa0, tlv(0x04, pdf))),
		"definite constructed OCTET STRING": envelope(oidSignedData,
			tlv(0xa0, tlv(0x24, tlv(0x04, pdf[:4]), tlv(0x04, pdf[4:])))),
		"nested chunks": envelope(oidSignedData,
			tlv(0xa0, indef(0x24, tlv(0x04, pdf[:2]), indef(0x24, tlv(0x04, pdf[2:5]), tlv(0x04)), tlv(0x24, tlv(0x04, pdf[5:]))))),
		"all indefinite": indef(0x30, oidSignedData, indef(0xa0, indef(0x30,
			tlv(0x02, []byte{1}), indef(0x31), indef(0x30, oidData, indef(0xa0, indef(0x24, tlv(0x04, pdf)))), indef(0x31)))),
		// [128] IMPLICIT, empty: walked to find the end of SignedData.
		"high tag number skipped": indef(0x30, oidSignedData, indef(0xa0, indef(0x30,
			tlv(0x02, []byte{1}), tlv(0x31), tlv(0x30, oidData, tlv(0xa0, tlv(0x04, pdf))), tlv(0x31),
			[]byte{0x9f, 0x81, 0x00, 0x00}))),
	}
	for name, letter := range ok {
		t.Run(name, func(t *testing.T) {
			got, err := installment.ExtractPDF(letter)
			require.NoError(t, err)
			assert.Equal(t, pdf, got)
		})
	}

	bad := map[string][]byte{
		"empty":                     nil,
		"HTML":                      []byte("<html>502 Bad Gateway</html>"),
		"enveloped data":            envelope(oidEnvelopedData, tlv(0xa0, tlv(0x04, pdf))),
		"no content":                envelope(oidSignedData),
		"content not a PDF":         envelope(oidSignedData, tlv(0xa0, tlv(0x04, []byte("hello")))),
		"content not OCTET STRING":  envelope(oidSignedData, tlv(0xa0, tlv(0x0c, pdf))),
		"two OCTET STRINGs":         envelope(oidSignedData, tlv(0xa0, tlv(0x04, pdf), tlv(0x04, pdf))),
		"chunk of another type":     envelope(oidSignedData, tlv(0xa0, tlv(0x24, tlv(0x0c, pdf)))),
		"trailing data":             append(envelope(oidSignedData, tlv(0xa0, tlv(0x04, pdf))), 0),
		"indefinite primitive":      envelope(oidSignedData, tlv(0xa0, append([]byte{0x04, 0x80}, append(pdf, 0, 0)...))),
		"no end-of-contents":        []byte{0x30, 0x80, 0x02, 0x01, 0x01},
		"stray end-of-contents":     []byte{0x30, 0x80, 0x00, 0x05, 0, 0, 0, 0, 0, 0, 0},
		"length over input":         []byte{0x30, 0x84, 0xff, 0xff, 0xff, 0xff, 0x06},
		"length of 5 octets":        []byte{0x30, 0x85, 0x01, 0x00, 0x00, 0x00, 0x00},
		"reserved length":           []byte{0x30, 0xff, 0x00},
		"unterminated high tag":     []byte{0x30, 0x80, 0x1f, 0x81, 0x81},
		"huge high tag":             []byte{0x30, 0x80, 0x1f, 0xff, 0xff, 0xff, 0xff, 0x7f, 0x00, 0x00, 0x00},
		"not a SEQUENCE":            tlv(0x31, oidSignedData),
		"content type not an OID":   tlv(0x30, tlv(0x02, []byte{1})),
		"SignedData not a SEQUENCE": tlv(0x30, oidSignedData, tlv(0xa0, tlv(0x31))),
	}
	for name, letter := range bad {
		t.Run(name, func(t *testing.T) {
			got, err := installment.ExtractPDF(letter)
			require.Error(t, err)
			assert.Nil(t, got)
		})
	}
}

// Nesting is bounded both in indefinite lengths and in OCTET STRING
// chunks, so a crafted letter cannot exhaust the stack.
func TestExtractPDF_deepNesting(t *testing.T) {
	const levels = 100_000
	deep := bytes.Repeat([]byte{0x30, 0x80}, levels)
	deep = append(deep, bytes.Repeat([]byte{0, 0}, levels)...)
	_, err := installment.ExtractPDF(deep)
	require.Error(t, err)

	chunks := tlv(0x04, []byte("%PDF"))
	for range 64 {
		chunks = tlv(0x24, chunks)
	}
	_, err = installment.ExtractPDF(envelope(oidSignedData, tlv(0xa0, chunks)))
	require.Error(t, err)
}

func FuzzExtractPDF(f *testing.F) {
	for _, name := range []string{"letter-der.p7s", "letter-ber.p7s", "letter-detached.p7s"} {
		f.Add(readFixture(f, name))
	}
	f.Add(envelope(oidSignedData, tlv(0xa0, indef(0x24, tlv(0x04, []byte("%PD")), tlv(0x04, []byte("F"))))))
	f.Add([]byte{0x30, 0x80, 0x30, 0x80, 0x00, 0x00, 0x00, 0x00})
	f.Fuzz(func(t *testing.T, letter []byte) {
		got, err := installment.ExtractPDF(letter)
		if err != nil {
			if got != nil {
				t.Fatalf("result %q with error %v", got, err)
			}
			return
		}
		if !bytes.HasPrefix(got, []byte("%PDF")) {
			t.Fatalf("result does not start with %%PDF: %q", got)
		}
		if len(got) > len(letter) {
			t.Fatalf("result of %d bytes from %d bytes of input", len(got), len(letter))
		}
	})
}
