// Package banktext prepares text that the bank sent for the fields and
// the text of the SDK's error types.
package banktext

// First returns the first n characters (not bytes) of s, or s if it has
// no more than that.
func First(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}

	return s
}
