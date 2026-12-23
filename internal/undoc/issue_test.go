package undoc_test

import (
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// fixedIssue is a form with every field set, in the spelling the
// webhook's unparsed report gives.
func fixedIssue() *undoc.IssueFields {
	return &undoc.IssueFields{
		Title:    "Undocumented behaviour: unparsed webhook:statement (data.statementItem.amount)",
		SDK:      "go-monobank-sdk (devel)",
		Platform: "linux/amd64 go1.26.2",
		Kind:     "unparsed",
		Where:    "webhook:statement",
		Reason:   "data.statementItem.amount: expected an integer, got a string",
		Shape:    `{"type":"StatementItem","data":{"account":string}}`,
		ShapeNote: "every value replaced by its JSON type; keys the SDK knows, and the value of \"type\" when it " +
			"is a type the SDK knows, are kept; other keys are shown as \"?\"",
	}
}

func TestIssueFields_Link(t *testing.T) {
	// The exact text, as the old private builder wrote it: the keys are
	// sorted by url.Values.Encode, and a space is a plus.
	want := "https://github.com/OlexiyOdarchuk/go-monobank-sdk/issues/new?" +
		"kind=unparsed" +
		"&platform=linux%2Famd64+go1.26.2" +
		"&reason=data.statementItem.amount%3A+expected+an+integer%2C+got+a+string" +
		"&sdk=go-monobank-sdk+%28devel%29" +
		"&shape=%7B%22type%22%3A%22StatementItem%22%2C%22data%22%3A%7B%22account%22%3Astring%7D%7D" +
		"&template=undocumented.yml" +
		"&title=Undocumented+behaviour%3A+unparsed+webhook%3Astatement+%28data.statementItem.amount%29" +
		"&where=webhook%3Astatement"
	assert.Equal(t, want, fixedIssue().Link())
}

func TestIssueFields_LinkFields(t *testing.T) {
	f := fixedIssue()
	link, err := url.Parse(f.Link())
	require.NoError(t, err)
	assert.Equal(t, undoc.IssueBaseURL, link.Scheme+"://"+link.Host+link.Path)
	q := link.Query()
	assert.Len(t, q, 8)
	for key, want := range map[string]string{
		"template": undoc.IssueTemplate,
		"title":    f.Title,
		"sdk":      f.SDK,
		"platform": f.Platform,
		"kind":     f.Kind,
		"where":    f.Where,
		"reason":   f.Reason,
		"shape":    f.Shape,
	} {
		assert.Equal(t, []string{want}, q[key], key)
	}
}

func TestIssueFields_Report(t *testing.T) {
	want := "Title: Undocumented behaviour: unparsed webhook:statement (data.statementItem.amount)\n" +
		"SDK: go-monobank-sdk (devel)\n" +
		"Platform: linux/amd64 go1.26.2\n" +
		"Kind: unparsed\n" +
		"Where: webhook:statement\n" +
		"Reason: data.statementItem.amount: expected an integer, got a string\n" +
		"Shape (every value replaced by its JSON type; keys the SDK knows, and the value of \"type\" when it " +
		"is a type the SDK knows, are kept; other keys are shown as \"?\"):\n" +
		`{"type":"StatementItem","data":{"account":string}}` + "\n"
	assert.Equal(t, want, fixedIssue().Report())

	// Each field is on a line of its own, so it can be pasted into the form by hand.
	f := fixedIssue()
	for _, v := range []string{f.Title, f.SDK, f.Platform, f.Kind, f.Where, f.Reason, f.Shape} {
		assert.Contains(t, f.Report(), v+"\n", v)
	}
}

// The note belongs to the caller: bodies differ in what is kept.
func TestIssueFields_Report_ShapeNote(t *testing.T) {
	f := fixedIssue()
	f.ShapeNote = "another way of writing it"
	assert.Contains(t, f.Report(), "\nShape (another way of writing it):\n"+f.Shape+"\n")
	assert.NotContains(t, f.Report(), "every value replaced")
	assert.Equal(t, fixedIssue().Link(), f.Link(), "the note is not a field of the form")
}

func TestIssueFields_FitShape_Fits(t *testing.T) {
	shape := `{"type":"StatementItem","data":{"account":string}}`

	f := fixedIssue()
	f.FitShape([]byte(shape), false)
	assert.Equal(t, shape, f.Shape)
	assert.NotContains(t, f.Report(), "cut to fit")

	// A shape already cut by its writer says so, even when it fits.
	f = fixedIssue()
	f.FitShape([]byte(shape), true)
	assert.Equal(t, shape+" ... (cut to fit the link)", f.Shape)
	assert.LessOrEqual(t, len(f.Link()), undoc.MaxIssueURL)
}

func TestIssueFields_FitShape_CutsToTheLimit(t *testing.T) {
	for name, tc := range map[string]struct {
		shape string
		// least is how much of the limit the link must fill: the shape is
		// not cut much more than it must be.
		least int
	}{
		// Each byte of these is one in the link, so the cut is exact.
		"letters": {strings.Repeat("a", 20000), undoc.MaxIssueURL - 4},
		// Quotes, colons and brackets are three bytes each in the link.
		"punctuation": {`{"k":[1,"s",null]}` + strings.Repeat(`,{"k":[1,"s",null]}`, 2000), 5 << 10},
	} {
		t.Run(name, func(t *testing.T) {
			f := fixedIssue()
			f.FitShape([]byte(tc.shape), false)

			link := f.Link()
			assert.LessOrEqual(t, len(link), undoc.MaxIssueURL)
			assert.GreaterOrEqual(t, len(link), tc.least, "the shape fills the room it has")
			assert.True(t, strings.HasSuffix(f.Shape, " ... (cut to fit the link)"), f.Shape[len(f.Shape)-40:])
			assert.True(t, strings.HasPrefix(f.Shape, tc.shape[:100]))

			// The report holds the same cut shape the link does.
			parsed, err := url.Parse(link)
			require.NoError(t, err)
			assert.Equal(t, f.Shape, parsed.Query().Get("shape"))
			assert.Contains(t, f.Report(), "\n"+f.Shape+"\n")
		})
	}
}

// A form whose other fields are already over the limit gets no shape at
// all, and the fit still ends.
func TestIssueFields_FitShape_NoRoomLeft(t *testing.T) {
	f := fixedIssue()
	f.Reason = strings.Repeat("ї", 100000)
	f.FitShape([]byte(strings.Repeat("a", 100)), false)
	assert.Equal(t, " ... (cut to fit the link)", f.Shape)
	assert.True(t, utf8.ValidString(f.Shape))

	f = fixedIssue()
	f.Reason = strings.Repeat("ї", 100000)
	f.FitShape(nil, false)
	assert.Empty(t, f.Shape)
}
