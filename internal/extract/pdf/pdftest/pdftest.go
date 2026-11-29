// Package pdftest writes small, valid PDF files for tests, so no PDF has to be committed.
package pdftest

import (
	"bytes"
	"crypto/md5"
	"crypto/rc4" //nolint:staticcheck // the PDF standard security handler is RC4; this builds one for a test
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
)

// Build returns a PDF with one page per text, drawn in Helvetica. A text with several lines
// becomes several lines on the page, and an empty text a page with nothing on it.
func Build(pages ...string) []byte {
	return BuildWithHeader("%PDF-1.4", pages...)
}

// BuildWithHeader is Build with another first line, for files whose header is not the usual one.
func BuildWithHeader(header string, pages ...string) []byte {
	return (&builder{header: header}).build(pages)
}

// builder writes the file. encrypt, when set, receives the object number and the bytes of
// every content stream and returns what is written in their place.
type builder struct {
	header  string
	encrypt func(object int, data []byte) []byte
	trailer string
	extra   []string
}

// escape makes a string safe inside a PDF literal string.
func escape(text string) string {
	text = strings.ReplaceAll(text, `\`, `\\`)
	text = strings.ReplaceAll(text, "(", `\(`)

	return strings.ReplaceAll(text, ")", `\)`)
}

// content draws the lines of a page, one below the other. An empty text draws nothing.
func content(text string) string {
	if text == "" {
		return ""
	}

	var stream strings.Builder
	stream.WriteString("BT /F1 12 Tf 72 720 Td 14 TL\n")
	for _, line := range strings.Split(text, "\n") {
		fmt.Fprintf(&stream, "(%s) Tj T*\n", escape(line))
	}
	stream.WriteString("ET")

	return stream.String()
}

func (b *builder) build(pages []string) []byte {
	var out bytes.Buffer
	var offsets []int

	object := func(number int, body string) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", number, body)
	}

	out.WriteString(b.header + "\n")

	kids := make([]string, len(pages))
	for i := range pages {
		kids[i] = fmt.Sprintf("%d 0 R", 4+2*i)
	}
	object(1, "<< /Type /Catalog /Pages 2 0 R >>")
	object(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages)))
	object(3, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i, text := range pages {
		pageNumber, contentNumber := 4+2*i, 5+2*i
		object(pageNumber, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", contentNumber))

		stream := []byte(content(text))
		if b.encrypt != nil {
			stream = b.encrypt(contentNumber, stream)
		}
		object(contentNumber, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	}

	next := 4 + 2*len(pages)
	for i, body := range b.extra {
		object(next+i, body)
	}
	total := next + len(b.extra)

	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", total)
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R %s >>\nstartxref\n%d\n%%%%EOF\n", total, b.trailer, xref)

	return out.Bytes()
}

// passwordPadding is the string the standard security handler pads passwords with.
var passwordPadding = []byte{
	0x28, 0xBF, 0x4E, 0x5E, 0x4E, 0x75, 0x8A, 0x41, 0x64, 0x00, 0x4E, 0x56, 0xFF, 0xFA, 0x01, 0x08,
	0x2E, 0x2E, 0x00, 0xB6, 0xD0, 0x68, 0x3E, 0x80, 0x2F, 0x0C, 0xA9, 0xFE, 0x64, 0x53, 0x69, 0x7A,
}

func padded(password string) []byte {
	return append([]byte(password), passwordPadding...)[:32]
}

func rc4Bytes(key, data []byte) []byte {
	cipher, err := rc4.NewCipher(key)
	if err != nil {
		panic(err)
	}
	out := make([]byte, len(data))
	cipher.XORKeyStream(out, data)

	return out
}

// BuildEncrypted returns a PDF protected with the 40-bit RC4 standard security handler
// (revision 2). Opening it needs the user password.
func BuildEncrypted(userPassword string, pages ...string) []byte {
	const permissions = -4
	id := []byte("0123456789abcdef")

	ownerKey := md5.Sum(padded("owner-secret"))
	owner := rc4Bytes(ownerKey[:5], padded(userPassword))

	hash := md5.New()
	hash.Write(padded(userPassword))
	hash.Write(owner)
	_ = binary.Write(hash, binary.LittleEndian, int32(permissions))
	hash.Write(id)
	key := hash.Sum(nil)[:5]

	user := rc4Bytes(key, passwordPadding)

	b := &builder{
		header: "%PDF-1.4",
		encrypt: func(object int, data []byte) []byte {
			objectKey := md5.Sum(append(append([]byte{}, key...), byte(object), byte(object>>8), byte(object>>16), 0, 0))

			return rc4Bytes(objectKey[:10], data)
		},
	}
	encryptObject := 4 + 2*len(pages)
	b.extra = []string{fmt.Sprintf("<< /Filter /Standard /V 1 /R 2 /O <%s> /U <%s> /P %d >>", hex.EncodeToString(owner), hex.EncodeToString(user), permissions)}
	b.trailer = fmt.Sprintf("/Encrypt %d 0 R /ID [<%s> <%s>]", encryptObject, hex.EncodeToString(id), hex.EncodeToString(id))

	return b.build(pages)
}
