package jsonfield

import (
	"bytes"
	"io"
)

// mark is the byte order mark of UTF-8.
var mark = []byte("\xef\xbb\xbf")

// WithoutMark returns data without one byte order mark at its start: RFC 8259,
// section 8.1, lets a parser ignore it. A second one stays, and the rest is
// then no JSON.
//
// Everything else that reads JSON here takes a body that went through it.
// Call it once, where a body is read, and again only for one that was kept as
// it came, such as that of an APIError. A webhook's body does not go through
// it: its signature covers the bytes.
func WithoutMark(data []byte) []byte { return bytes.TrimPrefix(data, mark) }

// WithMark puts back what [WithoutMark] or a [MarkSkipper] took away.
func WithMark(data []byte) []byte { return append(bytes.Clone(mark), data...) }

// MarkSkipper is [WithoutMark] for a stream.
type MarkSkipper struct {
	R io.Reader
	// Skipped says that there was a mark.
	Skipped bool

	started bool
	head    []byte
	err     error
}

// Read implements [io.Reader].
func (s *MarkSkipper) Read(p []byte) (int, error) {
	if !s.started {
		s.started = true
		buf, n := make([]byte, len(mark)), 0
		for n < len(buf) && s.err == nil {
			var more int
			more, s.err = s.R.Read(buf[n:])
			n += more
		}
		s.head = WithoutMark(buf[:n])
		s.Skipped = len(s.head) < n
	}
	if len(s.head) > 0 {
		n := copy(p, s.head)
		s.head = s.head[n:]

		return n, nil
	}
	if s.err != nil {
		return 0, s.err
	}

	return s.R.Read(p)
}
