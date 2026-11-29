// Package doc reads the Word 97 to 2003 binary format (.doc).
//
// It is a partial reader of a complex format: the text is found through the piece table and
// comes out as plain lines. Styles are not read, so there are no headings.
package doc

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

// MaxSize is the largest .doc file read.
const MaxSize = 50 << 20

// maxChars bounds the characters one document may hold, which bounds the time and memory a
// hostile piece table can ask for.
const maxChars = 32 << 20

const (
	wordMagic     = 0xA5EC
	word6Magic    = 0xA5DC
	firstWord97   = 0x00C1
	flagEncrypted = 0x0100
	flagTable1    = 0x0200
	clxPrc        = 0x01
	clxPcdt       = 0x02
	compressedBit = 0x40000000
	maxFieldDepth = 256
)

// Reader reads Word 97 to 2003 documents.
type Reader struct{}

// Extensions implements extract.Extractor.
func (Reader) Extensions() []string { return []string{".doc"} }

// MaxSize implements extract.Extractor.
func (Reader) MaxSize() int64 { return MaxSize }

// Extract implements extract.Extractor. The body is one section without a breadcrumb and the
// footnotes and endnotes follow in a "Footnotes" section. Headers, footers, comments and text
// boxes are left out, and so are field instructions; the visible result of a field is kept.
func (Reader) Extract(ctx context.Context, r io.ReaderAt, size int64) (extract.Result, error) {
	c, err := openCompound(ctx, r, size)
	if err != nil {
		return extract.Result{}, err
	}

	word, err := c.stream("WordDocument")
	if err != nil {
		return extract.Result{}, err
	}
	if word == nil {
		return extract.Result{}, extract.Fail(extract.ReasonUnsupported, errors.New("the file holds no Word document"))
	}
	f, err := parseFIB(word)
	if err != nil {
		return extract.Result{}, err
	}

	table, err := c.stream(f.tableName)
	if err != nil {
		return extract.Result{}, err
	}
	if table == nil || f.clxOffset+f.clxLength > int64(len(table)) {
		return extract.Result{}, corrupt("the piece table is outside the table stream")
	}

	pieces, err := parsePieces(table[f.clxOffset : f.clxOffset+f.clxLength])
	if err != nil {
		return extract.Result{}, err
	}
	if f.boxEnd > pieces.cps[len(pieces.cps)-1] {
		return extract.Result{}, corrupt("the text is longer than the piece table")
	}

	text, err := render(ctx, word, pieces, f)
	if err != nil {
		return extract.Result{}, err
	}

	return extract.Result{Sections: []extract.Section{
		{Text: tidy(text.main)},
		{Breadcrumb: "Footnotes", Text: tidy(text.notes)},
		{Breadcrumb: "Text boxes", Text: tidy(text.boxes)},
	}}, nil
}

// fib is what the reader needs from the file information block at the start of the stream.
type fib struct {
	tableName  string
	clxOffset  int64
	clxLength  int64
	mainEnd    int64
	footEnd    int64
	endnoteBeg int64
	end        int64
	boxEnd     int64
}

func parseFIB(word []byte) (fib, error) {
	if len(word) < 0x22 || (binary.LittleEndian.Uint16(word) != wordMagic && binary.LittleEndian.Uint16(word) != word6Magic) {
		return fib{}, extract.Fail(extract.ReasonUnsupported, errors.New("the file is not a Word document"))
	}
	if binary.LittleEndian.Uint16(word[2:]) < firstWord97 {
		return fib{}, extract.Fail(extract.ReasonUnsupported, errors.New("the file is from Word 95 or earlier"))
	}
	flags := binary.LittleEndian.Uint16(word[0x0A:])
	if flags&flagEncrypted != 0 {
		return fib{}, extract.Fail(extract.ReasonEncrypted, errors.New("the document is password protected"))
	}

	// FibBase is 32 bytes; the counted arrays follow it.
	at := 0x20
	rgW := int(binary.LittleEndian.Uint16(word[at:]))
	at += 2 + rgW*2
	if at+2 > len(word) {
		return fib{}, corrupt("the file information block is cut off")
	}
	rgLw := int(binary.LittleEndian.Uint16(word[at:]))
	longs := at + 2
	at = longs + rgLw*4
	if rgLw < 11 || at+2 > len(word) {
		return fib{}, corrupt("the file information block is cut off")
	}
	pairs := at + 2
	count := int(binary.LittleEndian.Uint16(word[at:]))
	const clxPair = 33
	if count <= clxPair || pairs+(clxPair+1)*8 > len(word) {
		return fib{}, corrupt("the file information block has no piece table")
	}

	long := func(i int) int64 { return int64(binary.LittleEndian.Uint32(word[longs+4*i:])) }
	f := fib{
		tableName: "0Table",
		clxOffset: int64(binary.LittleEndian.Uint32(word[pairs+clxPair*8:])),
		clxLength: int64(binary.LittleEndian.Uint32(word[pairs+clxPair*8+4:])),
	}
	if flags&flagTable1 != 0 {
		f.tableName = "1Table"
	}

	// The text is laid out as body, footnotes, headers, macros, comments, endnotes, text boxes.
	f.mainEnd = long(3)
	f.footEnd = f.mainEnd + long(4)
	f.endnoteBeg = f.footEnd + long(5) + long(6) + long(7)
	f.end = f.endnoteBeg + long(8)
	f.boxEnd = f.end + long(9)
	if f.boxEnd > maxChars {
		return fib{}, extract.Fail(extract.ReasonTooLarge, errors.New("the document holds too much text"))
	}

	return f, nil
}

type pieceTable struct {
	cps []int64
	fcs []uint32
}

func parsePieces(clx []byte) (pieceTable, error) {
	at := 0
	for at < len(clx) && clx[at] == clxPrc {
		if at+3 > len(clx) {
			return pieceTable{}, corrupt("the piece table is cut off")
		}
		at += 3 + int(binary.LittleEndian.Uint16(clx[at+1:]))
	}
	if at+5 > len(clx) || clx[at] != clxPcdt {
		return pieceTable{}, corrupt("the document has no piece table")
	}

	length := int(binary.LittleEndian.Uint32(clx[at+1:]))
	at += 5
	if length < 4 || (length-4)%12 != 0 || at+length > len(clx) {
		return pieceTable{}, corrupt("the piece table has a wrong size")
	}
	plc := clx[at : at+length]

	n := (length - 4) / 12
	p := pieceTable{cps: make([]int64, n+1), fcs: make([]uint32, n)}
	for i := range p.cps {
		p.cps[i] = int64(binary.LittleEndian.Uint32(plc[4*i:]))
		if i > 0 && p.cps[i] < p.cps[i-1] {
			return pieceTable{}, corrupt("the piece table is not in order")
		}
	}
	for i := range p.fcs {
		p.fcs[i] = binary.LittleEndian.Uint32(plc[4*(n+1)+8*i+2:])
	}

	return p, nil
}

type renderedText struct {
	main  string
	notes string
	boxes string
}

func render(ctx context.Context, word []byte, p pieceTable, f fib) (renderedText, error) {
	r := &renderer{fib: f}

	for i, fc := range p.fcs {
		start, end := p.cps[i], min(p.cps[i+1], f.boxEnd)
		if start >= f.boxEnd {
			break
		}
		if err := ctx.Err(); err != nil {
			return renderedText{}, err
		}

		count := end - start
		if fc&compressedBit != 0 {
			offset := int64(fc&^compressedBit) / 2
			if offset+count > int64(len(word)) {
				return renderedText{}, corrupt("a piece of text is outside the document stream")
			}
			for j, b := range word[offset : offset+count] {
				r.unit(start+int64(j), uint16(charmap.Windows1252.DecodeByte(b)))
			}
		} else {
			offset := int64(fc)
			if offset+2*count > int64(len(word)) {
				return renderedText{}, corrupt("a piece of text is outside the document stream")
			}
			for j := int64(0); j < count; j++ {
				r.unit(start+j, binary.LittleEndian.Uint16(word[offset+2*j:]))
			}
		}
	}

	return renderedText{main: r.main.String(), notes: r.notes.String(), boxes: r.boxes.String()}, nil
}

type region int

const (
	skipped region = iota
	body
	notes
	boxes
)

// renderer turns the characters of the document into text, one UTF-16 unit at a time.
type renderer struct {
	fib     fib
	main    strings.Builder
	notes   strings.Builder
	boxes   strings.Builder
	current region
	// fields holds, per open field, whether its instruction part is still being read.
	fields []bool
	hidden int
	high   uint16
	// cell is set after a cell mark: a second mark in a row ends the table row.
	cell bool
}

func (r *renderer) regionOf(cp int64) region {
	switch {
	case cp < r.fib.mainEnd:
		return body
	case cp < r.fib.footEnd:
		return notes
	case cp < r.fib.endnoteBeg:
		return skipped
	case cp < r.fib.end:
		return notes
	case cp < r.fib.boxEnd:
		return boxes
	}

	return skipped
}

func (r *renderer) unit(cp int64, u uint16) {
	if reg := r.regionOf(cp); reg != r.current {
		r.current = reg
		r.fields, r.hidden, r.high, r.cell = r.fields[:0], 0, 0, false
		if reg == notes {
			r.notes.WriteByte('\n')
		}
	}
	if r.current == skipped {
		return
	}

	out := &r.main
	switch r.current {
	case notes:
		out = &r.notes
	case boxes:
		out = &r.boxes
	}

	if r.high != 0 {
		high := r.high
		r.high = 0
		if u >= 0xDC00 && u < 0xE000 {
			if r.hidden == 0 {
				out.WriteRune(rune(high-0xD800)<<10 + rune(u-0xDC00) + 0x10000)
				r.cell = false
			}

			return
		}
	}

	switch {
	case u == 0x13:
		if len(r.fields) < maxFieldDepth {
			r.fields = append(r.fields, true)
			r.hidden++
		}

		return
	case u == 0x14:
		if n := len(r.fields); n > 0 && r.fields[n-1] {
			r.fields[n-1] = false
			r.hidden--
		}

		return
	case u == 0x15:
		if n := len(r.fields); n > 0 {
			if r.fields[n-1] {
				r.hidden--
			}
			r.fields = r.fields[:n-1]
		}

		return
	case r.hidden > 0:
		return
	case u >= 0xD800 && u < 0xDC00:
		r.high = u

		return
	case u >= 0xDC00 && u < 0xE000:
		return
	case u == 0x07:
		if r.cell {
			out.WriteByte('\n')
		} else {
			out.WriteByte('\t')
		}
		r.cell = true

		return
	}

	switch {
	case u == 0x0D || u == 0x0B || u == 0x0C:
		out.WriteByte('\n')
	case u == 0x09:
		out.WriteByte('\t')
	case u == 0x1E:
		out.WriteByte('-')
	case u < 0x20:
		return
	default:
		var buf [utf8.UTFMax]byte
		out.Write(buf[:utf8.EncodeRune(buf[:], rune(u))])
	}
	r.cell = false
}

// tidy trims every line and drops the blank ones.
func tidy(text string) string {
	lines := strings.Split(text, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if line = strings.TrimSpace(line); line != "" {
			kept = append(kept, line)
		}
	}

	return strings.Join(kept, "\n")
}
