package webhookurl_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurl"
)

// A letter of every script of Unicode 15 whose letters have the class R or AL
// (UAX #9): alone it makes a label, after a Latin letter it does not (RFC 5893,
// section 2). The digits of N'Ko and Adlam have the class R too.
func TestCheck_rightToLeftScripts(t *testing.T) {
	for r, script := range map[rune]string{
		'\U0001e900': "Adlam",
		'\u0620':     "Arabic",
		'\U00010b00': "Avestan",
		'\U00010fb0': "Chorasmian",
		'\U00010800': "Cypriot",
		'\U00010fe0': "Elymaic",
		'\U00010d00': "Hanifi Rohingya",
		'\U000108e0': "Hatran",
		'\u05d0':     "Hebrew",
		'\U00010840': "Imperial Aramaic",
		'\U00010b60': "Inscriptional Pahlavi",
		'\U00010b40': "Inscriptional Parthian",
		'\U00010a00': "Kharoshthi",
		'\U00010920': "Lydian",
		'\u0840':     "Mandaic",
		'\U00010ac0': "Manichaean",
		'\U0001e800': "Mende Kikakui",
		'\U000109a0': "Meroitic Cursive",
		'\U00010980': "Meroitic Hieroglyphs",
		'\U00010880': "Nabataean",
		'\u07ca':     "Nko",
		'\U00010c80': "Old Hungarian",
		'\U00010a80': "Old North Arabian",
		'\U00010f00': "Old Sogdian",
		'\U00010a60': "Old South Arabian",
		'\U00010c00': "Old Turkic",
		'\U00010f70': "Old Uyghur",
		'\U00010860': "Palmyrene",
		'\U00010900': "Phoenician",
		'\U00010b80': "Psalter Pahlavi",
		'\u0800':     "Samaritan",
		'\U00010f30': "Sogdian",
		'\u0710':     "Syriac",
		'\u0780':     "Thaana",
		'\U00010e80': "Yezidi",
		'\u07c1':     "N'Ko digit",
		'\U0001e951': "Adlam digit",
	} {
		err := webhookurl.Check("https://"+string(r)+".example/hook", errors.New("invalid"), nil)
		assert.NoError(t, err, script)
		err = webhookurl.Check("https://a"+string(r)+".example/hook", errors.New("invalid"), nil)
		assert.ErrorContains(t, err, "writing directions", script)
	}
}

// The rule is about the labels of the host, not about its port.
func TestCheck_portIsNoLabel(t *testing.T) {
	err := webhookurl.Check("https://example.com:\u0661/hook", errors.New("invalid"), nil)
	assert.EqualError(t, err, "invalid: it cannot be parsed")
}
