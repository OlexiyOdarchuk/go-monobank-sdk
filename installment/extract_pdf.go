package installment

import (
	"bytes"
	"errors"
	"fmt"
)

// ExtractPDF returns the PDF inside a guarantee letter from
// [Client.GuaranteeLetterPDF]. The bank sends the letter either as a
// PDF or as a PDF encapsulated in a CMS SignedData envelope (RFC 5652,
// the format of a .p7s file). A letter that is already a PDF is
// returned as is; from an envelope the encapsulated content is
// returned. Both DER and BER envelopes are read, including indefinite
// lengths and content split into several OCTET STRING chunks.
//
// ExtractPDF does not verify the signature, nor check who signed the
// envelope: it only unpacks it. Keep the original letter if you need
// the signed document.
//
// Anything else is an error: a detached signature (an envelope without
// the PDF in it), encapsulated content that is not a PDF, a malformed
// envelope or trailing bytes after it. The result may share memory
// with letter.
func ExtractPDF(letter []byte) ([]byte, error) {
	if bytes.HasPrefix(letter, pdfMagic) {
		return letter, nil
	}
	pdf, err := signedContent(letter)
	if err != nil {
		return nil, fmt.Errorf("installment: extract PDF: %w", err)
	}
	if !bytes.HasPrefix(pdf, pdfMagic) {
		return nil, errors.New("installment: extract PDF: signed content is not a PDF")
	}

	return pdf, nil
}

var pdfMagic = []byte("%PDF")

// signedContent returns the eContent of a CMS ContentInfo holding
// SignedData:
//
//	ContentInfo ::= SEQUENCE { contentType OID, content [0] EXPLICIT SignedData }
//	SignedData ::= SEQUENCE { version INTEGER, digestAlgorithms SET,
//	    encapContentInfo SEQUENCE { eContentType OID,
//	        eContent [0] EXPLICIT OCTET STRING OPTIONAL }, ... }
//
// The fields after encapContentInfo (certificates, signers) are not
// decoded; they are walked only as far as an indefinite length of an
// enclosing element needs to find its end.
func signedContent(b []byte) ([]byte, error) {
	if len(b) == 0 || b[0] != 0x30 { // a constructed universal SEQUENCE
		return nil, errors.New("neither a PDF nor a CMS envelope")
	}
	ci, rest, err := readBER(b, 0)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, errors.New("trailing data after the CMS envelope")
	}
	oid, rest, err := expectBER(ci.content, 1, berUniversal, false, berOID, "content type")
	if err != nil {
		return nil, err
	}
	// signedDataOID is the whole DER OID element; compare the value.
	if !bytes.Equal(oid.content, signedDataOID[2:]) {
		return nil, errors.New("CMS content type is not SignedData")
	}
	explicit, _, err := expectBER(rest, 1, berContext, true, 0, "content")
	if err != nil {
		return nil, err
	}
	sd, _, err := expectBER(explicit.content, 2, berUniversal, true, berSequence, "SignedData")
	if err != nil {
		return nil, err
	}
	_, rest, err = expectBER(sd.content, 3, berUniversal, false, berInteger, "SignedData version")
	if err != nil {
		return nil, err
	}
	_, rest, err = expectBER(rest, 3, berUniversal, true, berSet, "digest algorithms")
	if err != nil {
		return nil, err
	}
	eci, _, err := expectBER(rest, 3, berUniversal, true, berSequence, "encapsulated content info")
	if err != nil {
		return nil, err
	}
	_, rest, err = expectBER(eci.content, 4, berUniversal, false, berOID, "encapsulated content type")
	if err != nil {
		return nil, err
	}
	if len(rest) == 0 {
		return nil, errors.New("detached signature: the envelope carries no content")
	}
	eContent, _, err := expectBER(rest, 4, berContext, true, 0, "encapsulated content")
	if err != nil {
		return nil, err
	}
	octets, rest, err := readBER(eContent.content, 5)
	if err != nil {
		return nil, err
	}
	if octets.class != berUniversal || octets.tag != berOctetString || len(rest) != 0 {
		return nil, errors.New("malformed CMS envelope: encapsulated content is not one OCTET STRING")
	}
	if !octets.constructed {
		return octets.content, nil
	}

	// DER has the OCTET STRING primitive; BER may split it into chunks.
	return octetChunks(octets.content)
}

// octetChunks returns the concatenated contents of the OCTET STRING
// chunks in b, the content of a constructed OCTET STRING. A chunk may
// itself be constructed. The walk is one pass with an explicit stack:
// calling readBER per nesting level would read each byte once per
// level, and a crafted letter could make that seconds of CPU.
func octetChunks(b []byte) ([]byte, error) {
	type frame struct {
		end        int // the end of a definite frame; the parent's limit for an indefinite one
		indefinite bool
	}
	var (
		out   []byte
		stack []frame
		i     int
	)
	for {
		for len(stack) > 0 && !stack[len(stack)-1].indefinite && i == stack[len(stack)-1].end {
			stack = stack[:len(stack)-1]
		}
		limit := len(b)
		if len(stack) > 0 {
			limit = stack[len(stack)-1].end
		}
		if i == limit {
			if len(stack) == 0 {
				return out, nil
			}
			// Only an indefinite frame is left open here.
			return nil, errBERTruncated
		}
		if len(stack) > 0 && stack[len(stack)-1].indefinite && limit-i >= 2 && b[i] == 0 && b[i+1] == 0 {
			stack = stack[:len(stack)-1]
			i += 2
			continue
		}
		chunk, hdr, n, indefinite, err := readBERHeader(b[i:limit])
		if err != nil {
			return nil, err
		}
		if chunk.class != berUniversal || chunk.tag != berOctetString {
			return nil, errors.New("malformed CMS envelope: a content chunk is not an OCTET STRING")
		}
		if !chunk.constructed {
			out = append(out, b[i+hdr:i+hdr+n]...)
			i += hdr + n
			continue
		}
		if len(stack) >= maxBERDepth {
			return nil, errBERTooDeep
		}
		if indefinite {
			stack = append(stack, frame{end: limit, indefinite: true})
		} else {
			stack = append(stack, frame{end: i + hdr + n})
		}
		i += hdr
	}
}

// BER identifier classes and the universal tags signedContent reads.
const (
	berUniversal = 0
	berContext   = 2

	berInteger     = 2
	berOctetString = 4
	berOID         = 6
	berSequence    = 16
	berSet         = 17
)

// maxBERDepth bounds the nesting readBER and octetChunks follow.
// A CMS envelope needs fewer than ten levels on the path to the
// content; the bound keeps a crafted letter from exhausting the stack.
const maxBERDepth = 32

var (
	errBERTruncated = errors.New("malformed CMS envelope: truncated")
	errBERTooDeep   = errors.New("malformed CMS envelope: nested too deeply")
)

// berElement is one decoded TLV. content is a sub-slice of the input:
// for an indefinite length it excludes the end-of-contents octets.
type berElement struct {
	class       int
	constructed bool
	tag         int
	content     []byte
}

func (e berElement) is(class int, constructed bool, tag int) bool {
	return e.class == class && e.constructed == constructed && e.tag == tag
}

// expectBER reads the next element of b and checks its identifier.
func expectBER(b []byte, depth, class int, constructed bool, tag int, what string) (berElement, []byte, error) {
	if len(b) == 0 {
		return berElement{}, nil, fmt.Errorf("malformed CMS envelope: no %s", what)
	}
	e, rest, err := readBER(b, depth)
	if err != nil {
		return berElement{}, nil, err
	}
	if !e.is(class, constructed, tag) {
		return berElement{}, nil, fmt.Errorf("malformed CMS envelope: unexpected %s", what)
	}

	return e, rest, nil
}

// readBER reads one TLV from the front of b and returns it with the
// bytes after it. An indefinite length is resolved by reading the
// children up to the end-of-contents octets, which is the only
// recursion; depth bounds it.
func readBER(b []byte, depth int) (berElement, []byte, error) {
	e, hdr, n, indefinite, err := readBERHeader(b)
	if err != nil {
		return berElement{}, nil, err
	}
	if !indefinite {
		e.content = b[hdr : hdr+n]
		return e, b[hdr+n:], nil
	}
	if depth >= maxBERDepth {
		return berElement{}, nil, errBERTooDeep
	}
	p := b[hdr:]
	for {
		if len(p) >= 2 && p[0] == 0 && p[1] == 0 {
			e.content = b[hdr : len(b)-len(p)]
			return e, p[2:], nil
		}
		if _, p, err = readBER(p, depth+1); err != nil {
			return berElement{}, nil, err
		}
	}
}

// readBERHeader reads the identifier and length octets at the front of
// b and returns the identifier, the header length and, for a definite
// length, the content length. It allocates nothing: a definite length
// is returned only after it is checked against the bytes in b.
func readBERHeader(b []byte) (e berElement, hdr, n int, indefinite bool, err error) {
	if len(b) < 2 {
		return e, 0, 0, false, errBERTruncated
	}
	id := b[0]
	e = berElement{class: int(id >> 6), constructed: id&0x20 != 0, tag: int(id & 0x1f)}
	i := 1
	if e.tag == 0x1f {
		// High tag number: base-128 digits, the last one without bit 8.
		e.tag = 0
		for {
			if i >= len(b) {
				return e, 0, 0, false, errBERTruncated
			}
			c := b[i]
			i++
			if e.tag > 1<<20 {
				return e, 0, 0, false, errors.New("malformed CMS envelope: tag number too large")
			}
			e.tag = e.tag<<7 | int(c&0x7f)
			if c&0x80 == 0 {
				break
			}
		}
	}
	if e.class == berUniversal && e.tag == 0 {
		return e, 0, 0, false, errors.New("malformed CMS envelope: unexpected end-of-contents")
	}
	if i >= len(b) {
		return e, 0, 0, false, errBERTruncated
	}
	l := b[i]
	i++
	switch {
	case l == 0x80:
		if !e.constructed {
			return e, 0, 0, false, errors.New("malformed CMS envelope: indefinite length on a primitive element")
		}
		return e, i, 0, true, nil
	case l == 0xff:
		return e, 0, 0, false, errors.New("malformed CMS envelope: reserved length")
	}
	length := uint64(l)
	if l > 0x80 {
		k := int(l & 0x7f)
		// Four length octets already allow 4 GiB, far more than a letter.
		if k > 4 {
			return e, 0, 0, false, errors.New("malformed CMS envelope: length too large")
		}
		if len(b)-i < k {
			return e, 0, 0, false, errBERTruncated
		}
		length = 0
		for _, c := range b[i : i+k] {
			length = length<<8 | uint64(c)
		}
		i += k
	}
	if length > uint64(len(b)-i) {
		return e, 0, 0, false, errBERTruncated
	}

	return e, i, int(length), false, nil
}
