package jar_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// The id is made up, in the form of the share links of jars: 10 letters
// and digits.
const shareID = "3KnuZcZuKz"

func TestParseShareLink(t *testing.T) {
	for _, link := range []string{
		"https://send.monobank.ua/jar/" + shareID,
		"https://send.monobank.ua/jar/" + shareID + "/",
		"https://send.monobank.ua/jar/" + shareID + "?a=500&t=%6B",
		"https://send.monobank.ua/jar/" + shareID + "/?a=500",
		"https://send.monobank.ua/jar/" + shareID + "#top",
		"https://send.monobank.ua/jar/" + shareID + "?next=https://example.com/jar/other",
		"http://send.monobank.ua/jar/" + shareID,
		"HTTPS://Send.Monobank.UA/jar/" + shareID,
		"https://send.monobank.ua:443/jar/" + shareID,
		"http://send.monobank.ua:80/jar/" + shareID,
		"send.monobank.ua:443/jar/" + shareID,
		"send.monobank.ua/jar/" + shareID,
		"send.monobank.ua/jar/" + shareID + "?next=https://example.com/",
		" \t\nhttps://send.monobank.ua/jar/" + shareID + "\u00a0\n",
		// Older links have no /jar/.
		"https://send.monobank.ua/" + shareID,
		"https://send.monobank.ua/" + shareID + "/?a=1",
		"send.monobank.ua/" + shareID,
	} {
		id, err := jar.ParseShareLink(link)
		assert.NoError(t, err, link)
		assert.Equal(t, shareID, id, link)
	}
	// Ids of 9 characters exist too. The form of the link does not tell them
	// from another page of the site.
	for _, want := range []string{"123456789", "aB3dE6gH9"} {
		id, err := jar.ParseShareLink("https://send.monobank.ua/" + want)
		assert.NoError(t, err, want)
		assert.Equal(t, want, id)
	}
}

// With /jar/ the length of the id is not checked: the bank does not
// document it.
func TestParseShareLink_anyLengthAfterJar(t *testing.T) {
	for _, want := range []string{"a", "123456789", strings.Repeat("Z", 32)} {
		id, err := jar.ParseShareLink("https://send.monobank.ua/jar/" + want)
		require.NoError(t, err, want)
		assert.Equal(t, want, id)
	}
}

func TestParseShareLink_refused(t *testing.T) {
	for _, link := range []string{
		"", "   ", shareID, "/jar/" + shareID, "//send.monobank.ua/jar/" + shareID,
		"https://send.monobank.ua", "https://send.monobank.ua/", "https://send.monobank.ua?/jar/" + shareID,
		"https://send.monobank.ua/jar", "https://send.monobank.ua/jar/", "https://send.monobank.ua/jar/?a=1",
		// Another host, scheme or port. The long s and the Kelvin sign are
		// equal to s and k only under Unicode case folding.
		"https://ſend.monobank.ua/jar/" + shareID, "httpſ://send.monobank.ua/jar/" + shareID,
		"https://send.monobanK.ua/jar/" + shareID,
		"https://example.com/jar/" + shareID,
		"https://monobank.ua/jar/" + shareID,
		"https://www.send.monobank.ua/jar/" + shareID,
		"https://send.monobank.ua.example.com/jar/" + shareID,
		"https://send.monobank.ua@example.com/jar/" + shareID,
		"https://user@send.monobank.ua/jar/" + shareID,
		"ftp://send.monobank.ua/jar/" + shareID,
		"https://send.monobank.ua:8443/jar/" + shareID,
		"https://send.monobank.ua:80/jar/" + shareID,
		"http://send.monobank.ua:443/jar/" + shareID,
		"send.monobank.ua:80/jar/" + shareID,
		"https://https://send.monobank.ua/jar/" + shareID,
		// Another page of the site, or an old link whose id is not 9 or 10 long.
		"https://send.monobank.ua/terms", "https://send.monobank.ua/12345678", "https://send.monobank.ua/12345678901",
		"https://send.monobank.ua/widget.html?longJarId=" + shareID,
		"https://send.monobank.ua/JAR/" + shareID, "https://send.monobank.ua//jar/" + shareID,
		"https://send.monobank.ua/jar/" + shareID + "/more", "https://send.monobank.ua/jar/" + shareID + "//",
		"https://send.monobank.ua/jar/jar/" + shareID,
		// Not letters and digits.
		"https://send.monobank.ua/jar/3Knu-cZuKz", "https://send.monobank.ua/3Knu-cZuKz",
		"https://send.monobank.ua/jar/" + shareID + ".", "https://send.monobank.ua/jar/3KnuZcZuKя",
		"https://send.monobank.ua/jar/%33KnuZcZuKz", "https://send.monobank.ua/jar/ " + shareID,
		"<https://send.monobank.ua/jar/" + shareID + ">", "Збір: https://send.monobank.ua/jar/" + shareID,
	} {
		id, err := jar.ParseShareLink(link)
		assert.ErrorIs(t, err, jar.ErrInvalidShareLink, link)
		assert.Empty(t, id, link)
		if err != nil {
			assert.NotContains(t, err.Error(), "3Knu", "the text does not repeat the link")
		}
	}
}

// A link PayLink makes leads back to its id.
func TestParseShareLink_readsPayLink(t *testing.T) {
	link, err := jar.PayLink(shareID, money.UAH(500), "https://x/ ?#& код")
	require.NoError(t, err)
	id, err := jar.ParseShareLink(link)
	require.NoError(t, err)
	assert.Equal(t, shareID, id)
}

func TestByShortID_refusesWhatIsNoID(t *testing.T) {
	for _, tc := range []struct {
		id   string
		want error
	}{
		{"", jar.ErrEmptyClientID},
		{" ", jar.ErrEmptyClientID},
		{"\t\u00a0\n", jar.ErrEmptyClientID},
		{"https://send.monobank.ua/jar/" + shareID, jar.ErrInvalidClientID},
		{"jar/" + shareID, jar.ErrInvalidClientID},
		{" " + shareID, jar.ErrInvalidClientID},
		{shareID + "\n", jar.ErrInvalidClientID},
		{"3Knu-cZuKz", jar.ErrInvalidClientID},
		{"3KnuZcZuKя", jar.ErrInvalidClientID},
		{"\u200b", jar.ErrInvalidClientID},
	} {
		s := &scriptedBank{steps: []bankStep{okShort}}
		info, err := clientOver(t, s).ByShortID(t.Context(), tc.id)
		assert.Nil(t, info, "%q", tc.id)
		assert.ErrorIs(t, err, tc.want, "%q", tc.id)
		if err != nil {
			assert.NotContains(t, err.Error(), "3Knu", "the text does not repeat the id")
		}
		assert.Zero(t, s.count(), "%q: nothing is sent", tc.id)
	}
}

func TestByShortID_sendsLettersAndDigits(t *testing.T) {
	for _, id := range []string{shareID, "a", "0"} {
		s := &scriptedBank{steps: []bankStep{okShort}}
		_, err := clientOver(t, s).ByShortID(t.Context(), id)
		require.NoError(t, err, id)
		require.Equal(t, 1, s.count())
		assert.JSONEq(t, `{"c":"hello","clientId":"`+id+`","Pc":"random"}`, s.calls[0].body)
	}
}
