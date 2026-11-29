package office

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
	"github.com/gkoos/confluence2md-indexer/internal/extract/office/officetest"
)

// readWith runs an extractor the way the indexer does.
func readWith(t *testing.T, e extract.Extractor, data []byte) (extract.Result, error) {
	t.Helper()

	return extract.Run(context.Background(), e, bytes.NewReader(data), int64(len(data)), time.Minute)
}

func readDOCX(t *testing.T, data []byte) (extract.Result, error) {
	t.Helper()

	return readWith(t, DOCX{}, data)
}

// lowerLimits lowers the archive limits for one test.
func lowerLimits(t *testing.T, change func()) {
	t.Helper()

	saved := limits
	t.Cleanup(func() { limits = saved })
	change()
}

func sectionOf(t *testing.T, result extract.Result, breadcrumb string) string {
	t.Helper()

	for _, section := range result.Sections {
		if section.Breadcrumb == breadcrumb {
			return section.Text
		}
	}
	t.Fatalf("no section %q in %+v", breadcrumb, result.Sections)

	return ""
}

const headingStyles = `
<w:style w:type="paragraph" w:styleId="Cim1"><w:name w:val="Cím 1"/><w:pPr><w:outlineLvl w:val="0"/></w:pPr></w:style>
<w:style w:type="paragraph" w:styleId="Cim2"><w:name w:val="Cím 2"/><w:basedOn w:val="Cim1"/><w:pPr><w:outlineLvl w:val="1"/></w:pPr></w:style>
<w:style w:type="paragraph" w:styleId="Egyedi"><w:name w:val="Egyedi"/><w:basedOn w:val="Cim2"/></w:style>
<w:style w:type="paragraph" w:styleId="Heading3"><w:name w:val="heading 3"/></w:style>
<w:style w:type="paragraph" w:styleId="Body"><w:name w:val="Body Text"/></w:style>`

func TestDOCXHeadingsBecomeBreadcrumbsWhateverTheirStyleIdsAre(t *testing.T) {
	data := officetest.DOCX{
		Styles: headingStyles,
		Body: officetest.P("", "Intro text before headings") +
			officetest.P("Cim1", "Deployment") +
			officetest.P("Body", "Release steps overview") +
			officetest.P("Egyedi", "Rollback") +
			officetest.P("Body", "restore the previous release") +
			officetest.P("Heading3", "Database") +
			officetest.P("Body", "migrate backwards") +
			officetest.P("Cim1", "Appendix") +
			officetest.P("Body", "glossary"),
	}.File()

	result, err := readDOCX(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	want := []extract.Section{
		{Breadcrumb: "", Text: "Intro text before headings"},
		{Breadcrumb: "Deployment", Text: "Deployment\nRelease steps overview"},
		{Breadcrumb: "Deployment > Rollback", Text: "Rollback\nrestore the previous release"},
		{Breadcrumb: "Deployment > Rollback > Database", Text: "Database\nmigrate backwards"},
		{Breadcrumb: "Appendix", Text: "Appendix\nglossary"},
	}
	if fmt.Sprint(result.Sections) != fmt.Sprint(want) {
		t.Fatalf("sections = %+v\nwant      %+v", result.Sections, want)
	}
	if result.Title != "Deployment" {
		t.Fatalf("title = %q, want the first heading when the document has no title", result.Title)
	}
}

func TestDOCXParagraphOutlineLevelOverridesTheStyle(t *testing.T) {
	direct := `<w:p><w:pPr><w:outlineLvl w:val="0"/></w:pPr>` + officetest.Run("Direct heading") + `</w:p>`
	body := `<w:p><w:pPr><w:pStyle w:val="Cim1"/><w:outlineLvl w:val="9"/></w:pPr>` + officetest.Run("Demoted") + `</w:p>`
	data := officetest.DOCX{Styles: headingStyles, Body: direct + officetest.P("", "under it") + body}.File()

	result, err := readDOCX(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, "Direct heading"); got != "Direct heading\nunder it\nDemoted" {
		t.Fatalf("section = %q, want a paragraph with outline level 9 to be body text", got)
	}
}

func TestDOCXWithoutAStylesPartStillFindsBuiltInHeadings(t *testing.T) {
	data := officetest.DOCX{Body: officetest.P("Heading1", "Overview") + officetest.P("", "words")}.File()

	result, err := readDOCX(t, data)
	if err != nil || len(result.Sections) != 1 || result.Sections[0].Breadcrumb != "Overview" {
		t.Fatalf("result = %+v, %v", result, err)
	}
}

func TestDOCXTableRowsBecomeOneLineEach(t *testing.T) {
	table := `<w:tbl>` +
		`<w:tr><w:tc>` + officetest.P("", "Name") + `</w:tc><w:tc>` + officetest.P("", "Role") + officetest.P("", "second paragraph") + `</w:tc></w:tr>` +
		`<w:tr><w:tc>` + officetest.P("", "Ann") + `</w:tc><w:tc>` + officetest.P("", "Admin") + `</w:tc></w:tr>` +
		`<w:tr><w:tc>` + officetest.P("", "") + `</w:tc></w:tr>` +
		`</w:tbl>`
	data := officetest.DOCX{Body: officetest.P("", "before") + table + officetest.P("", "after")}.File()

	result, err := readDOCX(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, ""); got != "before\nName\tRole second paragraph\nAnn\tAdmin\nafter" {
		t.Fatalf("text = %q", got)
	}
}

func TestDOCXKeepsInsertedTextAndDropsDeletedText(t *testing.T) {
	body := `<w:p>` + officetest.Run("kept ") +
		`<w:ins w:id="1">` + officetest.Run("inserted ") + `</w:ins>` +
		`<w:del w:id="2"><w:r><w:delText>deleted</w:delText></w:r>` + officetest.Run("also deleted") + `</w:del>` +
		`<w:moveFrom>` + officetest.Run("moved away") + `</w:moveFrom>` +
		`<w:moveTo>` + officetest.Run("moved here") + `</w:moveTo>` +
		`</w:p>`

	result, err := readDOCX(t, officetest.DOCX{Body: body}.File())
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, ""); got != "kept inserted moved here" {
		t.Fatalf("text = %q", got)
	}
}

func TestDOCXRunsMayHoldTabsAndBreaks(t *testing.T) {
	body := `<w:p><w:r><w:t>a</w:t><w:tab/><w:t>b</w:t><w:br/><w:t>c</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:tabs><w:tab w:val="left" w:pos="720"/></w:tabs></w:pPr>` + officetest.Run("stops are not text") + `</w:p>`

	result, err := readDOCX(t, officetest.DOCX{Body: body}.File())
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, ""); got != "a\tb\nc\nstops are not text" {
		t.Fatalf("text = %q", got)
	}
}

func TestDOCXTextBoxesCountOnceAndMathIsNotWordText(t *testing.T) {
	box := `<w:p><w:r><mc:AlternateContent>` +
		`<mc:Choice><w:drawing><w:txbxContent>` + officetest.P("", "boxed") + `</w:txbxContent></w:drawing></mc:Choice>` +
		`<mc:Fallback><w:pict><w:txbxContent>` + officetest.P("", "boxed") + `</w:txbxContent></w:pict></mc:Fallback>` +
		`</mc:AlternateContent></w:r>` + officetest.Run("after") + `</w:p>`
	math := `<w:p><m:oMath><m:r><m:t>x+y</m:t></m:r></m:oMath>` + officetest.Run("equation text") + `</w:p>`

	result, err := readDOCX(t, officetest.DOCX{Body: box + math}.File())
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	got := sectionOf(t, result, "")
	if strings.Count(got, "boxed") != 1 || !strings.Contains(got, "after") || !strings.Contains(got, "equation text") || strings.Contains(got, "x+y") {
		t.Fatalf("text = %q, want the text box once and the math left out", got)
	}
}

func TestDOCXLeavesOutHeadersFootersAndComments(t *testing.T) {
	data := officetest.DOCX{
		Body: officetest.P("", "body words"),
		Extra: []officetest.Part{
			{Name: "word/header1.xml", Body: `<w:hdr ` + officetest.WordNamespaces + `>` + officetest.P("", "HEADER NOISE") + `</w:hdr>`},
			{Name: "word/footer1.xml", Body: `<w:ftr ` + officetest.WordNamespaces + `>` + officetest.P("", "FOOTER NOISE") + `</w:ftr>`},
			{Name: "word/comments.xml", Body: `<w:comments ` + officetest.WordNamespaces + `>` + officetest.P("", "COMMENT NOISE") + `</w:comments>`},
		},
	}.File()

	result, err := readDOCX(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if text := fmt.Sprint(result.Sections); strings.Contains(text, "NOISE") {
		t.Fatalf("sections = %s, want only the body", text)
	}
}

func TestDOCXFootnotesAndEndnotesFollowUnderOneHeading(t *testing.T) {
	data := officetest.DOCX{
		Body:      officetest.P("Heading1", "Chapter") + officetest.P("", "main text"),
		Footnotes: `<w:footnote w:type="separator" w:id="-1"><w:p><w:r><w:separator/></w:r></w:p></w:footnote><w:footnote w:id="1">` + officetest.P("", "see the manual") + `</w:footnote>`,
		Endnotes:  `<w:endnote w:id="1">` + officetest.P("", "see the appendix") + `</w:endnote>`,
	}.File()

	result, err := readDOCX(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, "Footnotes"); got != "Footnotes\nsee the manual\nsee the appendix" {
		t.Fatalf("notes = %q", got)
	}
	if got := sectionOf(t, result, "Chapter"); got != "Chapter\nmain text" {
		t.Fatalf("chapter = %q, the notes must not leak into it", got)
	}
	if result.Title != "Chapter" {
		t.Fatalf("title = %q, the notes heading must not become the title", result.Title)
	}
}

func TestDOCXTitleComesFromTheDocumentProperties(t *testing.T) {
	data := officetest.DOCX{Title: "  Release   Guide ", Body: officetest.P("Heading1", "Overview") + officetest.P("", "x")}.File()

	result, err := readDOCX(t, data)
	if err != nil || result.Title != "Release Guide" {
		t.Fatalf("title = %q, %v, want the properties title with its blanks collapsed", result.Title, err)
	}

	blank := officetest.DOCX{Title: "   ", Body: officetest.P("Heading1", "Overview") + officetest.P("", "x")}.File()
	result, err = readDOCX(t, blank)
	if err != nil || result.Title != "Overview" {
		t.Fatalf("title = %q, %v, want a blank title ignored", result.Title, err)
	}
}

func TestDOCXWithoutTextHasNoText(t *testing.T) {
	_, err := readDOCX(t, officetest.DOCX{Body: officetest.P("", "")}.File())
	if extract.ReasonOf(err) != extract.ReasonNoText {
		t.Fatalf("reason = %q (%v), want %q", extract.ReasonOf(err), err, extract.ReasonNoText)
	}
}

func TestDOCXThatIsReallyAnotherPackageIsUnsupported(t *testing.T) {
	data := officetest.Zip(
		officetest.Part{Name: "_rels/.rels", Body: officetest.Relationships([2]string{"officeDocument", "xl/workbook.xml"})},
		officetest.Part{Name: "xl/workbook.xml", Body: `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"/>`},
	)

	_, err := readDOCX(t, data)
	if extract.ReasonOf(err) != extract.ReasonUnsupported {
		t.Fatalf("reason = %q (%v), want %q", extract.ReasonOf(err), err, extract.ReasonUnsupported)
	}
}

func TestDOCXThatIsNotAZipFileIsCorrupt(t *testing.T) {
	_, err := readDOCX(t, []byte("this is not a package"))
	if extract.ReasonOf(err) != extract.ReasonCorrupt {
		t.Fatalf("reason = %q (%v)", extract.ReasonOf(err), err)
	}
}

func utf16le(text string) []byte {
	var out []byte
	for _, r := range text {
		out = append(out, byte(r), byte(r>>8))
	}

	return out
}

func TestCompoundFilesAreToldApart(t *testing.T) {
	padding := make([]byte, 5000)

	protected := append(append(append([]byte{}, oleMagic...), padding...), utf16le("EncryptedPackage")...)
	if _, err := readDOCX(t, protected); extract.ReasonOf(err) != extract.ReasonEncrypted {
		t.Fatalf("reason = %q (%v), want a password protected package reported as %q", extract.ReasonOf(err), err, extract.ReasonEncrypted)
	}

	legacy := append(append([]byte{}, oleMagic...), padding...)
	if _, err := readDOCX(t, legacy); extract.ReasonOf(err) != extract.ReasonUnsupported {
		t.Fatalf("reason = %q (%v), want an old binary file reported as %q", extract.ReasonOf(err), err, extract.ReasonUnsupported)
	}
}

func TestHoldsTextFindsStringsAcrossBlockBoundaries(t *testing.T) {
	const block = 1 << 20
	needle := "EncryptedPackage"
	for _, at := range []int{0, block - 5, block - 1, block, block + 3, 2*block - 7} {
		data := make([]byte, 2*block+100)
		copy(data[at:], utf16le(needle))
		if !holdsText(bytes.NewReader(data), int64(len(data)), needle) {
			t.Fatalf("string at offset %d was not found", at)
		}
	}
	if holdsText(bytes.NewReader(make([]byte, 3*block)), 3*block, needle) {
		t.Fatal("found a string in zeros")
	}
}

// deepDocument nests paragraphs inside each other.
func deepDocument(depth int) []byte {
	return officetest.DOCX{Body: strings.Repeat("<w:p>", depth) + officetest.Run("deep") + strings.Repeat("</w:p>", depth)}.File()
}

func TestDOCXThatNestsTooDeeplyIsRejected(t *testing.T) {
	if _, err := readDOCX(t, deepDocument(10)); err != nil {
		t.Fatalf("a shallow document must read: %v", err)
	}
	_, err := readDOCX(t, deepDocument(2000))
	if extract.ReasonOf(err) != extract.ReasonCorrupt || !strings.Contains(fmt.Sprint(err), "nests deeper") {
		t.Fatalf("reason = %q (%v), want %q", extract.ReasonOf(err), err, extract.ReasonCorrupt)
	}
}

func TestDOCXDoesNotExpandEntitiesFromADoctype(t *testing.T) {
	external := `<!DOCTYPE w:document [<!ENTITY xxe SYSTEM "file:///etc/hosts"><!ENTITY lol "lol lol lol">]>`
	data := officetest.Zip(
		officetest.Part{Name: "_rels/.rels", Body: officetest.Relationships([2]string{"officeDocument", "word/document.xml"})},
		officetest.Part{Name: "word/document.xml", Body: `<?xml version="1.0"?>` + external +
			`<w:document ` + officetest.WordNamespaces + `><w:body><w:p><w:r><w:t>&xxe; &lol;</w:t></w:r></w:p></w:body></w:document>`},
	)

	result, err := readDOCX(t, data)
	if extract.ReasonOf(err) != extract.ReasonCorrupt {
		t.Fatalf("reason = %q (%v) with %+v, want a reference to an entity that is not defined to fail the part", extract.ReasonOf(err), err, result)
	}
}

func TestArchiveWithTooManyEntriesIsRejected(t *testing.T) {
	lowerLimits(t, func() { limits.entries = 5 })

	parts := []officetest.Part{{Name: "_rels/.rels", Body: officetest.Relationships([2]string{"officeDocument", "word/document.xml"})}}
	for i := 0; i < 10; i++ {
		parts = append(parts, officetest.Part{Name: fmt.Sprintf("extra/%d.txt", i), Body: "x"})
	}

	_, err := readDOCX(t, officetest.Zip(parts...))
	if extract.ReasonOf(err) != extract.ReasonCorrupt || !strings.Contains(fmt.Sprint(err), "files") {
		t.Fatalf("reason = %q (%v)", extract.ReasonOf(err), err)
	}
}

func TestArchiveThatCompressesTooWellIsRejected(t *testing.T) {
	lowerLimits(t, func() { limits.ratio = 50; limits.ratioFloor = 1 << 10 })

	body := `<w:document ` + officetest.WordNamespaces + `><w:body>` + strings.Repeat("<w:p/>", 200000) + `</w:body></w:document>`
	data := officetest.Zip(
		officetest.Part{Name: "_rels/.rels", Body: officetest.Relationships([2]string{"officeDocument", "word/document.xml"})},
		officetest.Part{Name: "word/document.xml", Body: body},
	)

	_, err := readDOCX(t, data)
	if extract.ReasonOf(err) != extract.ReasonCorrupt || !strings.Contains(fmt.Sprint(err), "compressed more than") {
		t.Fatalf("reason = %q (%v)", extract.ReasonOf(err), err)
	}
}

func TestArchiveThatExpandsBeyondWhatItDeclaresIsRejected(t *testing.T) {
	// The directory claims 100 bytes; the data inflates to many megabytes.
	var compressed bytes.Buffer
	deflater, err := flate.NewWriter(&compressed, flate.BestCompression)
	if err != nil {
		t.Fatalf("flate: %v", err)
	}
	_, _ = deflater.Write([]byte(`<w:document ` + officetest.WordNamespaces + `><w:body>`))
	chunk := []byte(strings.Repeat("<w:p/>", 10000))
	for i := 0; i < 300; i++ {
		_, _ = deflater.Write(chunk)
	}
	_ = deflater.Close()

	var archiveBytes bytes.Buffer
	writer := zip.NewWriter(&archiveBytes)
	rels, _ := writer.Create("_rels/.rels")
	_, _ = rels.Write([]byte(officetest.Relationships([2]string{"officeDocument", "word/document.xml"})))
	raw, err := writer.CreateRaw(&zip.FileHeader{Name: "word/document.xml", Method: zip.Deflate, CompressedSize64: uint64(compressed.Len()), UncompressedSize64: 100})
	if err != nil {
		t.Fatalf("create raw: %v", err)
	}
	_, _ = raw.Write(compressed.Bytes())
	_ = writer.Close()

	_, readErr := readDOCX(t, archiveBytes.Bytes())
	if extract.ReasonOf(readErr) != extract.ReasonCorrupt {
		t.Fatalf("reason = %q (%v), want a part that outgrows its directory entry to fail", extract.ReasonOf(readErr), readErr)
	}
}

// endless produces bytes until it is closed, the way a part that never stops inflating would.
type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}

	return len(p), nil
}
func (endless) Close() error { return nil }

func TestGuardedReaderCutsOffAPartAtTheLimits(t *testing.T) {
	for name, setup := range map[string]struct{ entry, total int64 }{
		"entry limit": {entry: 1000, total: 1 << 30},
		"total limit": {entry: 1 << 30, total: 1000},
	} {
		t.Run(name, func(t *testing.T) {
			g := &guardedReader{reader: endless{}, archive: &archive{totalLeft: setup.total}, entryLeft: setup.entry, name: "part.xml"}

			n, err := io.Copy(io.Discard, g)
			if n != 1000 || extract.ReasonOf(err) != extract.ReasonCorrupt || !strings.Contains(fmt.Sprint(err), "beyond the limit") {
				t.Fatalf("read %d bytes, err = %v, want the read stopped at the limit with a failure", n, err)
			}
		})
	}
}

func TestGuardedReaderAcceptsAPartThatEndsExactlyAtTheLimit(t *testing.T) {
	g := &guardedReader{reader: io.NopCloser(bytes.NewReader(make([]byte, 1000))), archive: &archive{totalLeft: 1 << 30}, entryLeft: 1000, name: "part.xml"}

	if n, err := io.Copy(io.Discard, g); n != 1000 || err != nil {
		t.Fatalf("read %d bytes, err = %v, want a part of exactly the limit to be read whole", n, err)
	}
}

func TestDOCXStopsWhenTheContextIsCancelled(t *testing.T) {
	data := officetest.DOCX{Body: strings.Repeat(officetest.P("", "paragraph"), 5000)}.File()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := DOCX{}.Extract(ctx, bytes.NewReader(data), int64(len(data)))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation", err)
	}
}

func TestDOCXThatDeclaresAnotherEncodingIsRejected(t *testing.T) {
	data := officetest.Zip(
		officetest.Part{Name: "_rels/.rels", Body: officetest.Relationships([2]string{"officeDocument", "word/document.xml"})},
		officetest.Part{Name: "word/document.xml", Body: `<?xml version="1.0" encoding="windows-1252"?><w:document ` + officetest.WordNamespaces + `><w:body>` + officetest.P("", "text") + `</w:body></w:document>`},
	)

	_, err := readDOCX(t, data)
	if extract.ReasonOf(err) != extract.ReasonCorrupt {
		t.Fatalf("reason = %q (%v), want an encoding the decoder cannot read to fail the part", extract.ReasonOf(err), err)
	}
}
