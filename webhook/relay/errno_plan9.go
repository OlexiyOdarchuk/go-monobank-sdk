package relay

// errnoText returns "": an error of Plan 9 is a text and not a number.
func errnoText(error) string { return "" }
