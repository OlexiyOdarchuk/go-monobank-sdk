package corporate

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The corporate spec (v261113) gives the logo of RegistrationKeyRequest and of
// UpdateCompanyRequest as "PNG або JPEG" and answers a registration with
// another type 400 (example logo-wrong-type). The first bytes are those of the
// two formats: the PNG signature (PNG specification, 5.2) and the JPEG SOI
// marker followed by the first byte of the next marker.
const (
	wantPNGStart  = "\x89PNG\r\n\x1a\n"
	wantJPEGStart = "\xff\xd8\xff"

	wrongTypeText = "corporate: logo is empty or not a PNG or JPEG image"
)

// testPNG is the shortest logo the SDK sends as a PNG, and testPNGBase64 is the
// text it becomes in the body.
const testPNGBase64 = "iVBORw0KGgo="

func testPNG() []byte { return []byte(wantPNGStart) }

// logoOfSize is a logo of n bytes that starts as a PNG.
func logoOfSize(n int) []byte {
	b := make([]byte, n)
	copy(b, wantPNGStart)

	return b
}

// encodedImages are whole images written by the standard library's encoders, so
// the accepted starts do not rest on the constants above alone.
func encodedImages(t *testing.T) (pngImage, jpegImage []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	var p, j bytes.Buffer
	require.NoError(t, png.Encode(&p, img))
	require.NoError(t, jpeg.Encode(&j, img, nil))

	return p.Bytes(), j.Bytes()
}

// logoCalls are the two calls that send a logo, each with only the logo varied.
func logoCalls() map[string]func(t *testing.T, p *registrationProbe, logo []byte) error {
	return map[string]func(t *testing.T, p *registrationProbe, logo []byte) error{
		"Register": func(t *testing.T, p *registrationProbe, logo []byte) error {
			t.Helper()
			in := validRegistration()
			in.Logo = logo
			out, err := p.c.Register(t.Context(), in)
			assert.Equal(t, err == nil, out != nil)

			return err
		},
		"UpdateCompany": func(t *testing.T, p *registrationProbe, logo []byte) error {
			t.Helper()
			out, err := p.c.UpdateCompany(t.Context(), &UpdateCompanyRequest{Logo: logo})
			assert.Equal(t, err == nil, out != nil)

			return err
		},
	}
}

func TestLogoType_sent(t *testing.T) {
	pngImage, jpegImage := encodedImages(t)
	logos := map[string][]byte{
		"PNG image":           pngImage,
		"JPEG image":          jpegImage,
		"PNG signature only":  []byte(wantPNGStart),
		"JPEG start only":     []byte(wantJPEGStart),
		"JPEG with JFIF":      []byte(wantJPEGStart + "\xe0\x00\x10JFIF\x00"),
		"JPEG with Exif":      []byte(wantJPEGStart + "\xe1\x00\x10Exif\x00"),
		"JPEG with DQT first": []byte(wantJPEGStart + "\xdb\x00\x43"),
	}
	for call, do := range logoCalls() {
		for name, logo := range logos {
			t.Run(call+"/"+name, func(t *testing.T) {
				p := newRegistrationProbe(t)
				require.NoError(t, do(t, p, logo))
				sent := p.sent()
				require.Len(t, sent, 1)
				var body struct {
					Logo string `json:"logo"`
				}
				require.NoError(t, json.Unmarshal(sent[0], &body))
				assert.Equal(t, base64.StdEncoding.EncodeToString(logo), body.Logo)
			})
		}
	}
}

func TestLogoType_refused(t *testing.T) {
	pngImage, jpegImage := encodedImages(t)
	logos := map[string][]byte{
		"base64 text of a PNG":  []byte(base64.StdEncoding.EncodeToString(pngImage)),
		"base64 text of a JPEG": []byte(base64.StdEncoding.EncodeToString(jpegImage)),
		"data URL of a PNG":     []byte("data:image/png;base64," + base64.StdEncoding.EncodeToString(pngImage)),
		"data URL of a JPEG":    []byte("data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpegImage)),
		"SVG":                   []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`),
		"WebP":                  []byte("RIFF\x1a\x00\x00\x00WEBPVP8L"),
		"GIF":                   []byte("GIF89a\x01\x00\x01\x00"),
		"BMP":                   []byte("BM\x46\x00\x00\x00"),
		"one zero byte":         {0},
		"text PNG":              []byte("PNG"),
		"space before a PNG":    append([]byte(" "), pngImage...),
		"BOM before a PNG":      append([]byte("\xef\xbb\xbf"), pngImage...),
		"space before a JPEG":   append([]byte(" "), jpegImage...),
		"PNG with CRLF as LF":   []byte("\x89PNG\n\x1a\n\x00\x00\x00\rIHDR"),
		"PNG read as UTF-8":     []byte("\xef\xbf\xbdPNG\r\n\x1a\n"),
	}
	// Every start that is cut short, and every one with a single wrong byte.
	for format, start := range map[string]string{"PNG": wantPNGStart, "JPEG": wantJPEGStart} {
		for i := range len(start) {
			if i > 0 {
				logos[fmt.Sprintf("%s start cut to %d", format, i)] = []byte(start[:i])
			}
			b := append([]byte(start), "0123456789"...)
			b[i] ^= 1
			logos[fmt.Sprintf("%s start, wrong byte %d", format, i)] = b
		}
	}
	for call, do := range logoCalls() {
		for name, logo := range logos {
			t.Run(call+"/"+name, func(t *testing.T) {
				p := newRegistrationProbe(t)
				err := do(t, p, logo)
				require.ErrorIs(t, err, ErrLogoWrongType)
				assert.NotErrorIs(t, err, ErrLogoTooLarge)
				assert.NotErrorIs(t, err, ErrInvalidRegistration)
				assert.NotErrorIs(t, err, ErrInvalidCompanyUpdate)
				var apiErr *monobank.APIError
				assert.NotErrorAs(t, err, &apiErr)
				// The whole text: it holds nothing of the logo.
				assert.EqualError(t, err, wrongTypeText)
				p.requireNothingSent(t)
			})
		}
	}
}

// The logo is a required field of the registration, so an empty one is not an
// image either. In an update it means "not set": it is left out of the body.
func TestLogoType_emptyLogo(t *testing.T) {
	for name, logo := range map[string][]byte{"nil": nil, "empty": {}} {
		t.Run("Register/"+name, func(t *testing.T) {
			p := newRegistrationProbe(t)
			in := validRegistration()
			in.Logo = logo
			out, err := p.c.Register(t.Context(), in)
			require.ErrorIs(t, err, ErrLogoWrongType)
			assert.EqualError(t, err, wrongTypeText)
			assert.Nil(t, out)
			p.requireNothingSent(t)
		})
		t.Run("UpdateCompany/"+name, func(t *testing.T) {
			p := newRegistrationProbe(t)
			email := "test@example.org"
			_, err := p.c.UpdateCompany(t.Context(), &UpdateCompanyRequest{Logo: logo, Email: &email})
			require.NoError(t, err)
			_, err = p.c.UpdateCompany(t.Context(), &UpdateCompanyRequest{Logo: logo, RemoveLogo: true})
			require.NoError(t, err)
			sent := p.sent()
			require.Len(t, sent, 2)
			assert.JSONEq(t, `{"email":"test@example.org"}`, string(sent[0]))
			assert.JSONEq(t, `{"removeLogo":true}`, string(sent[1]))

			_, err = p.c.UpdateCompany(t.Context(), &UpdateCompanyRequest{Logo: logo})
			require.ErrorIs(t, err, ErrInvalidCompanyUpdate)
			assert.NotErrorIs(t, err, ErrLogoWrongType)
		})
	}
}

// The size is checked before the type, and the type before the other fields.
func TestLogoType_orderOfChecks(t *testing.T) {
	p := newRegistrationProbe(t)
	in := validRegistration()
	in.Phone = "1"

	in.Logo = make([]byte, MaxRegistrationLogoBytes+1)
	_, err := p.c.Register(t.Context(), in)
	require.ErrorIs(t, err, ErrLogoTooLarge)
	assert.NotErrorIs(t, err, ErrLogoWrongType)

	in.Logo = make([]byte, MaxRegistrationLogoBytes)
	_, err = p.c.Register(t.Context(), in)
	require.ErrorIs(t, err, ErrLogoWrongType)
	assert.NotErrorIs(t, err, ErrInvalidRegistration)

	blank := " "
	_, err = p.c.UpdateCompany(t.Context(), &UpdateCompanyRequest{
		Logo: make([]byte, MaxUpdateLogoBytes+1), Permissions: &blank,
	})
	require.ErrorIs(t, err, ErrLogoTooLarge)
	assert.NotErrorIs(t, err, ErrLogoWrongType)

	_, err = p.c.UpdateCompany(t.Context(), &UpdateCompanyRequest{
		Logo: make([]byte, MaxUpdateLogoBytes), Permissions: &blank,
	})
	require.ErrorIs(t, err, ErrLogoWrongType)
	assert.NotErrorIs(t, err, ErrInvalidCompanyUpdate)

	// RemoveLogo does not excuse a logo: the spec ignores it when a logo is given.
	_, err = p.c.UpdateCompany(t.Context(), &UpdateCompanyRequest{Logo: []byte("png"), RemoveLogo: true})
	require.ErrorIs(t, err, ErrLogoWrongType)
	p.requireNothingSent(t)
}

func TestErrLogoWrongType_throughWrapping(t *testing.T) {
	in := validRegistration()
	in.Logo = []byte("png")
	_, err := newRegistrationProbe(t).c.Register(t.Context(), in)
	assert.True(t, errors.Is(fmt.Errorf("registering: %w", err), ErrLogoWrongType))
	assert.NotErrorIs(t, ErrLogoWrongType, ErrLogoTooLarge)
}
