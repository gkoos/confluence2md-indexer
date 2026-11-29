// Package rtf reads Rich Text Format documents.
package rtf

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

// MaxSize is the largest RTF file read.
const MaxSize = 50 << 20

// maxDepth bounds the nesting of groups, which a parser would otherwise hold on its stack.
const maxDepth = 1000

// checkEvery is how many bytes are read between looks at the context.
const checkEvery = 1 << 16

// Reader reads RTF documents.
type Reader struct{}

// Extensions implements extract.Extractor.
func (Reader) Extensions() []string { return []string{".rtf"} }

// MaxSize implements extract.Extractor.
func (Reader) MaxSize() int64 { return MaxSize }

// Extract implements extract.Extractor. The text comes out as one section without a
// breadcrumb. Paragraphs, line breaks and table rows become lines, table cells are separated
// by tabs, and the font, colour and style tables, headers, footers, pictures, field
// instructions and every other ignorable destination are left out.
func (Reader) Extract(ctx context.Context, r io.ReaderAt, size int64) (extract.Result, error) {
	if err := ctx.Err(); err != nil {
		return extract.Result{}, err
	}

	data, err := io.ReadAll(io.NewSectionReader(r, 0, size))
	if err != nil {
		return extract.Result{}, err
	}
	if !bytes.HasPrefix(data, []byte("{\\rtf")) {
		return extract.Result{}, extract.Fail(extract.ReasonCorrupt, errors.New("the file does not start like an RTF document"))
	}

	p := &parser{ctx: ctx, data: data, codePage: 1252, group: group{unicodeSkip: 1}}
	if err := p.run(); err != nil {
		return extract.Result{}, err
	}

	text := tidy(p.out.String())
	if text == "" {
		return extract.Result{}, nil
	}

	return extract.Result{Sections: []extract.Section{{Text: text}}}, nil
}

// group is the state a group opens with and gives back when it closes.
type group struct {
	skipped     bool
	fresh       bool
	unicodeSkip int
	// skipNext is how many characters after a \u escape are its ANSI fallback.
	skipNext int
	// upr marks a group that is skipped only because it is the ANSI half of a Unicode pair.
	upr bool
	// locked marks a group inside a destination that is skipped for another reason, which a
	// Unicode twin must not undo.
	locked bool
}

type parser struct {
	ctx      context.Context
	data     []byte
	pos      int
	codePage int
	group    group
	stack    []group
	out      strings.Builder
	pending  []byte
	// highSurrogate holds the first half of a pair written as two \u escapes.
	highSurrogate rune
	checked       int
}

func (p *parser) run() error {
	for p.pos < len(p.data) {
		if p.pos-p.checked >= checkEvery {
			p.checked = p.pos
			if err := p.ctx.Err(); err != nil {
				return err
			}
		}

		c := p.data[p.pos]
		switch c {
		case '{':
			p.pos++
			if len(p.stack) >= maxDepth {
				return extract.Fail(extract.ReasonCorrupt, errors.New("the groups are nested too deeply"))
			}
			p.flush()
			p.stack = append(p.stack, p.group)
			p.group.locked = p.group.locked || (p.group.skipped && !p.group.upr)
			p.group.upr = false
			p.group.fresh = true
		case '}':
			p.pos++
			p.flush()
			if len(p.stack) > 0 {
				p.group = p.stack[len(p.stack)-1]
				p.stack = p.stack[:len(p.stack)-1]
			}
		case '\\':
			p.pos++
			p.control()
		case '\r', '\n':
			p.pos++
		default:
			p.pos++
			p.group.fresh = false
			p.byteText(c)
		}
	}
	p.flush()

	return nil
}

// byteText handles one character of the document's code page.
func (p *parser) byteText(c byte) {
	if p.group.skipped {
		return
	}
	if p.group.skipNext > 0 {
		p.group.skipNext--

		return
	}
	if c < 0x80 && len(p.pending) == 0 {
		p.out.WriteByte(c)

		return
	}
	// Behind a pending byte this can be the second byte of a double-byte character.
	p.pending = append(p.pending, c)
}

// codePageByte handles a \'hh escape. Unlike a plain character it stays a code page byte
// below 0x80 too, because that can be the second byte of a double-byte character.
func (p *parser) codePageByte(c byte) {
	if p.group.skipped {
		return
	}
	if p.group.skipNext > 0 {
		p.group.skipNext--

		return
	}
	p.pending = append(p.pending, c)
}

// flush decodes the bytes of the code page that have piled up.
func (p *parser) flush() {
	if len(p.pending) == 0 {
		return
	}
	// The decoders replace what they cannot read, so they report no error worth acting on.
	decoded, _ := codePageEncoding(p.codePage).NewDecoder().Bytes(p.pending)
	p.out.Write(decoded)
	p.pending = p.pending[:0]
}

func (p *parser) write(s string) {
	if p.group.skipped {
		return
	}
	p.flush()
	p.out.WriteString(s)
}

// control reads what follows a backslash.
func (p *parser) control() {
	if p.pos >= len(p.data) {
		return
	}

	c := p.data[p.pos]
	if !isLetter(c) {
		p.pos++
		p.symbol(c)

		return
	}

	start := p.pos
	for p.pos < len(p.data) && isLetter(p.data[p.pos]) {
		p.pos++
	}
	word := string(p.data[start:p.pos])

	param, hasParam := 0, false
	numberStart := p.pos
	if p.pos < len(p.data) && (p.data[p.pos] == '-' || isDigit(p.data[p.pos])) {
		p.pos++
		for p.pos < len(p.data) && isDigit(p.data[p.pos]) {
			p.pos++
		}
		if n, err := strconv.Atoi(string(p.data[numberStart:p.pos])); err == nil {
			param, hasParam = n, true
		}
	}
	// One space after a control word belongs to it.
	if p.pos < len(p.data) && p.data[p.pos] == ' ' {
		p.pos++
	}

	p.word(word, param, hasParam)
}

func (p *parser) symbol(c byte) {
	fresh := p.group.fresh
	p.group.fresh = false

	switch c {
	case '*':
		// An ignorable destination: a reader that does not know it skips the whole group.
		if fresh {
			p.group.skipped = true
		}
		p.group.fresh = fresh
	case '\'':
		if p.pos+1 >= len(p.data) {
			p.pos = len(p.data)

			return
		}
		value, err := strconv.ParseUint(string(p.data[p.pos:p.pos+2]), 16, 8)
		p.pos += 2
		if err == nil {
			p.codePageByte(byte(value))
		}
	case '\\', '{', '}':
		p.emit(string(rune(c)))
	case '~':
		p.emit("\u00a0")
	case '_':
		p.emit("-")
	case '\r', '\n':
		p.emit("\n")
	}
}

// emit writes the text of a character that the document spells out, which also counts as one
// of the fallback characters of a \u escape before it.
func (p *parser) emit(s string) {
	if p.group.skipped {
		return
	}
	if p.group.skipNext > 0 {
		p.group.skipNext--

		return
	}
	p.write(s)
}

// skippedDestinations are the groups whose content is not document text.
var skippedDestinations = map[string]bool{
	"fonttbl": true, "colortbl": true, "stylesheet": true, "info": true, "pict": true,
	"header": true, "headerl": true, "headerr": true, "headerf": true,
	"footer": true, "footerl": true, "footerr": true, "footerf": true,
	"themedata": true, "colorschememapping": true, "latentstyles": true, "datastore": true,
	"listtable": true, "listoverridetable": true, "rsidtbl": true, "generator": true,
	"xmlnstbl": true, "objdata": true, "fldinst": true, "private": true, "pgdsctbl": true,
	"revtbl": true, "template": true, "filetbl": true, "bkmkstart": true, "bkmkend": true,
	"shpinst": true, "upr": true,
}

var specialCharacters = map[string]string{
	"emdash": "\u2014", "endash": "\u2013", "bullet": "\u2022", "lquote": "\u2018",
	"rquote": "\u2019", "ldblquote": "\u201c", "rdblquote": "\u201d", "emspace": " ",
	"enspace": " ", "qmspace": " ", "tab": "\t", "cell": "\t", "nestcell": "\t",
	"par": "\n", "line": "\n", "row": "\n", "nestrow": "\n", "sect": "\n", "page": "\n",
}

func (p *parser) word(word string, param int, hasParam bool) {
	fresh := p.group.fresh
	p.group.fresh = false

	if fresh && skippedDestinations[word] {
		p.group.skipped = true
		p.group.upr = word == "upr"

		return
	}

	switch word {
	case "ud":
		// The Unicode twin of an \upr group is the text to read, unless an enclosing
		// destination is skipped for good.
		if !p.group.locked {
			p.group.skipped = false
		}
	case "ansicpg":
		if hasParam {
			p.flush()
			p.codePage = param
		}
	case "uc":
		if hasParam && param >= 0 && param <= 8 {
			p.group.unicodeSkip = param
		}
	case "u":
		if hasParam {
			p.unicode(param)
		}
	case "bin":
		if hasParam && param > 0 {
			p.pos += min(param, len(p.data)-p.pos)
		}
	default:
		if s, ok := specialCharacters[word]; ok {
			p.emit(s)
		}
	}
}

// unicode handles \uN, which gives a UTF-16 unit as a signed number and is followed by
// the ANSI fallback that the \ucN count says to skip.
func (p *parser) unicode(param int) {
	if p.group.skipped {
		return
	}
	if param < 0 {
		param += 1 << 16
	}
	unit := rune(param)
	p.group.skipNext = p.group.unicodeSkip

	switch {
	case unit >= 0xD800 && unit < 0xDC00:
		p.highSurrogate = unit

		return
	case unit >= 0xDC00 && unit < 0xE000:
		pair := utf16.DecodeRune(p.highSurrogate, unit)
		p.highSurrogate = 0
		p.write(string(pair))

		return
	}
	p.write(string(unit))
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isDigit(c byte) bool  { return c >= '0' && c <= '9' }

// codePageEncoding maps a Windows code page number to its decoder. The pages that cover
// Western, Central and Eastern European, Cyrillic, Greek, Turkish, Hebrew, Arabic, Baltic and
// Vietnamese text, Thai, the old DOS pages and the East Asian double-byte pages are known;
// any other number is read as Windows-1252.
func codePageEncoding(page int) encoding.Encoding {
	switch page {
	case 437:
		return charmap.CodePage437
	case 850:
		return charmap.CodePage850
	case 852:
		return charmap.CodePage852
	case 866:
		return charmap.CodePage866
	case 874:
		return charmap.Windows874
	case 932:
		return japanese.ShiftJIS
	case 936:
		return simplifiedchinese.GBK
	case 949:
		return korean.EUCKR
	case 950:
		return traditionalchinese.Big5
	case 1250:
		return charmap.Windows1250
	case 1251:
		return charmap.Windows1251
	case 1253:
		return charmap.Windows1253
	case 1254:
		return charmap.Windows1254
	case 1255:
		return charmap.Windows1255
	case 1256:
		return charmap.Windows1256
	case 1257:
		return charmap.Windows1257
	case 1258:
		return charmap.Windows1258
	case 10000:
		return charmap.Macintosh
	default:
		return charmap.Windows1252
	}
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
