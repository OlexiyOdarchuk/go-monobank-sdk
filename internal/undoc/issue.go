package undoc

import "net/url"

// IssueFields are the fields of the issue form, by their ids. A package
// whose reports are not built by [Report] (webhook.Unparsed) fills them
// and gets the link and the text that can be pasted into the form by
// hand; the title and the reason are the caller's, and carry no value
// from a body.
type IssueFields struct {
	Title, SDK, Platform, Kind, Where, Reason, Shape string
	// ShapeNote says how Shape was written: what replaced the values and
	// which keys and values were kept. Only [IssueFields.Report] shows it.
	ShapeNote string
}

// Link is the form's address with every field filled in. It does not cut
// anything: [IssueFields.FitShape] does that to the shape first.
func (f *IssueFields) Link() string {
	return IssueBaseURL + "?" + url.Values{
		"template": {IssueTemplate},
		"title":    {f.Title},
		"sdk":      {f.SDK},
		"platform": {f.Platform},
		"kind":     {f.Kind},
		"where":    {f.Where},
		"reason":   {f.Reason},
		"shape":    {f.Shape},
	}.Encode()
}

// Report is the fields as text, to paste into the form by hand.
func (f *IssueFields) Report() string {
	return "Title: " + f.Title + "\nSDK: " + f.SDK + "\nPlatform: " + f.Platform + "\nKind: " + f.Kind +
		"\nWhere: " + f.Where + "\nReason: " + f.Reason +
		"\nShape (" + f.ShapeNote + "):\n" + f.Shape + "\n"
}

// FitShape sets Shape to shape, cut until [IssueFields.Link] is at most
// [MaxIssueURL] bytes. cut says shape was already cut by its writer; the
// result then ends with a note that says so, as it does after a cut made
// here. The other fields must be set first; when they alone do not fit,
// Shape ends up empty, or with the note only.
func (f *IssueFields) FitShape(shape []byte, cut bool) {
	for {
		f.Shape = string(shape)
		if cut {
			f.Shape += " ... (cut to fit the link)"
		}
		over := len(f.Link()) - MaxIssueURL
		if over <= 0 || len(shape) == 0 {
			return
		}
		// A byte of the shape is at most 3 in the link (%XX), so this
		// cuts at least what is needed, and not much more.
		n := max(len(shape)-(over+2)/3, 0)
		shape, cut = shape[:n], true
	}
}
