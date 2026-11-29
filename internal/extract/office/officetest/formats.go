package officetest

import (
	"fmt"
	"strings"
)

const (
	// ODFNamespaces declares the prefixes the OpenDocument fixtures use.
	ODFNamespaces = `xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" ` +
		`xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" ` +
		`xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" ` +
		`xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0" ` +
		`xmlns:dc="http://purl.org/dc/elements/1.1/" ` +
		`xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0"`

	odtMimetype = "application/vnd.oasis.opendocument.text"
)

// OP is an OpenDocument paragraph. The text is XML and may carry spans and the like.
func OP(text string) string { return `<text:p>` + text + `</text:p>` }

// OH is an OpenDocument heading of a level.
func OH(level int, text string) string {
	return fmt.Sprintf(`<text:h text:outline-level="%d">%s</text:h>`, level, text)
}

// OTable is an OpenDocument table of rows of cell texts.
func OTable(rows ...[]string) string {
	var out strings.Builder
	out.WriteString(`<table:table table:name="T1">`)
	for _, row := range rows {
		out.WriteString(`<table:table-row>`)
		for _, cell := range row {
			out.WriteString(`<table:table-cell office:value-type="string">` + OP(cell) + `</table:table-cell>`)
		}
		out.WriteString(`</table:table-row>`)
	}
	out.WriteString(`</table:table>`)

	return out.String()
}

// ODT describes an OpenDocument text. Body is the inside of office:text.
type ODT struct {
	Body  string
	Title string
	// Mimetype overrides the type the package declares.
	Mimetype string
	// Encrypted makes the manifest declare the content encrypted.
	Encrypted bool
	// Extra parts are added to the package.
	Extra []Part
}

// File writes the package.
func (o ODT) File() []byte {
	mimetype := o.Mimetype
	if mimetype == "" {
		mimetype = odtMimetype
	}

	encryption := ""
	if o.Encrypted {
		encryption = `<manifest:encryption-data manifest:checksum-type="SHA1/1K" manifest:checksum="AAAA"/>`
	}
	manifest := `<?xml version="1.0" encoding="UTF-8"?><manifest:manifest ` + ODFNamespaces + `>` +
		`<manifest:file-entry manifest:full-path="/" manifest:media-type="` + mimetype + `"/>` +
		`<manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml">` + encryption + `</manifest:file-entry>` +
		`</manifest:manifest>`

	parts := []Part{
		{Name: "mimetype", Body: mimetype},
		{Name: "META-INF/manifest.xml", Body: manifest},
		{Name: "content.xml", Body: `<?xml version="1.0" encoding="UTF-8"?><office:document-content ` + ODFNamespaces + `><office:body><office:text>` + o.Body + `</office:text></office:body></office:document-content>`},
	}
	if o.Title != "" {
		parts = append(parts, Part{Name: "meta.xml", Body: `<?xml version="1.0" encoding="UTF-8"?><office:document-meta ` + ODFNamespaces + `><office:meta><dc:title>` + o.Title + `</dc:title></office:meta></office:document-meta>`})
	}

	return Zip(append(parts, o.Extra...)...)
}

const (
	// PresentationNamespaces declares the prefixes the PowerPoint fixtures use.
	PresentationNamespaces = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" ` +
		`xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" ` +
		`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
		`xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"`
)

// shape is a PowerPoint shape holding paragraphs, as a placeholder of a kind when one is given.
func shape(placeholder string, paragraphs ...string) string {
	properties := ""
	if placeholder != "" {
		properties = `<p:ph type="` + placeholder + `"/>`
	}
	var body strings.Builder
	for _, text := range paragraphs {
		body.WriteString(`<a:p><a:r><a:t>` + text + `</a:t></a:r></a:p>`)
	}

	return `<p:sp><p:nvSpPr><p:cNvPr id="2" name="Shape"/><p:cNvSpPr/><p:nvPr>` + properties + `</p:nvPr></p:nvSpPr><p:spPr/>` +
		`<p:txBody><a:bodyPr/>` + body.String() + `</p:txBody></p:sp>`
}

// SlideTitle is a title placeholder.
func SlideTitle(text string) string { return shape("title", text) }

// SlideText is a shape without a placeholder kind.
func SlideText(paragraphs ...string) string { return shape("", paragraphs...) }

// SlidePlaceholder is a placeholder of any kind, such as "ftr" or "sldNum".
func SlidePlaceholder(kind string, paragraphs ...string) string { return shape(kind, paragraphs...) }

// SlideField is a shape whose only text is a field, as a slide number is.
func SlideField(kind string) string {
	return `<p:sp><p:nvSpPr><p:cNvPr id="3" name="Number"/><p:cNvSpPr/><p:nvPr><p:ph type="` + kind + `"/></p:nvPr></p:nvSpPr><p:spPr/>` +
		`<p:txBody><a:bodyPr/><a:p><a:fld id="{1}" type="slidenum"><a:t>‹#›</a:t></a:fld></a:p></p:txBody></p:sp>`
}

// SlideTable is a table of rows of cell texts.
func SlideTable(rows ...[]string) string {
	var out strings.Builder
	out.WriteString(`<p:graphicFrame><a:graphic><a:graphicData><a:tbl>`)
	for _, row := range rows {
		out.WriteString(`<a:tr>`)
		for _, cell := range row {
			out.WriteString(`<a:tc><a:txBody><a:bodyPr/><a:p><a:r><a:t>` + cell + `</a:t></a:r></a:p></a:txBody></a:tc>`)
		}
		out.WriteString(`</a:tr>`)
	}
	out.WriteString(`</a:tbl></a:graphicData></a:graphic></p:graphicFrame>`)

	return out.String()
}

// Slide is the content of one slide, and of its notes page when Notes is not empty. Both are
// the inside of the shape tree.
type Slide struct {
	Shapes string
	Notes  string
}

// PPTX describes a presentation. Slides are stored as slide1.xml, slide2.xml and so on, in the
// order given; Order lists the slide numbers (counted from one) in the order the presentation
// shows them, and defaults to the stored order.
type PPTX struct {
	Slides []Slide
	Order  []int
	Title  string
	Extra  []Part
}

// File writes the package.
func (p PPTX) File() []byte {
	order := p.Order
	if len(order) == 0 {
		for i := range p.Slides {
			order = append(order, i+1)
		}
	}

	var ids strings.Builder
	var presentationRels [][2]string
	for i, number := range order {
		fmt.Fprintf(&ids, `<p:sldId id="%d" r:id="rId%d"/>`, 256+i, i+1)
		presentationRels = append(presentationRels, [2]string{"slide", fmt.Sprintf("slides/slide%d.xml", number)})
	}

	root := [][2]string{{"officeDocument", "ppt/presentation.xml"}}
	if p.Title != "" {
		root = append(root, [2]string{"http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties", "docProps/core.xml"})
	}
	parts := []Part{
		{Name: "[Content_Types].xml", Body: xmlHeader + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`},
		{Name: "_rels/.rels", Body: Relationships(root...)},
		{Name: "ppt/presentation.xml", Body: xmlHeader + `<p:presentation ` + PresentationNamespaces + `><p:sldIdLst>` + ids.String() + `</p:sldIdLst></p:presentation>`},
		{Name: "ppt/_rels/presentation.xml.rels", Body: Relationships(presentationRels...)},
	}
	if p.Title != "" {
		parts = append(parts, Part{Name: "docProps/core.xml", Body: CoreProperties(p.Title)})
	}

	for i, slide := range p.Slides {
		number := i + 1
		parts = append(parts, Part{
			Name: fmt.Sprintf("ppt/slides/slide%d.xml", number),
			Body: xmlHeader + `<p:sld ` + PresentationNamespaces + `><p:cSld><p:spTree>` + slide.Shapes + `</p:spTree></p:cSld></p:sld>`,
		})
		if slide.Notes != "" {
			parts = append(parts,
				Part{Name: fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", number), Body: Relationships([2]string{"notesSlide", fmt.Sprintf("../notesSlides/notesSlide%d.xml", number)})},
				Part{Name: fmt.Sprintf("ppt/notesSlides/notesSlide%d.xml", number), Body: xmlHeader + `<p:notes ` + PresentationNamespaces + `><p:cSld><p:spTree>` + slide.Notes + `</p:spTree></p:cSld></p:notes>`},
			)
		}
	}

	return Zip(append(parts, p.Extra...)...)
}

const sheetNamespaces = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` +
	`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`

// Row is a worksheet row of cells, each written with CellText, CellNumber and the like.
func Row(cells ...string) string { return `<row>` + strings.Join(cells, "") + `</row>` }

// CellShared is a cell that points into the shared strings.
func CellShared(ref string, index int) string {
	return fmt.Sprintf(`<c r="%s" t="s"><v>%d</v></c>`, ref, index)
}

// CellNumber is a numeric cell in a style.
func CellNumber(ref string, value string, style int) string {
	return fmt.Sprintf(`<c r="%s" s="%d"><v>%s</v></c>`, ref, style, value)
}

// CellBool is a boolean cell.
func CellBool(ref string, value string) string {
	return fmt.Sprintf(`<c r="%s" t="b"><v>%s</v></c>`, ref, value)
}

// CellFormula is a cell with a formula and the string it last evaluated to.
func CellFormula(ref string, formula string, cached string) string {
	return fmt.Sprintf(`<c r="%s" t="str"><f>%s</f><v>%s</v></c>`, ref, formula, cached)
}

// CellInline is a cell with an inline string; the text is the inside of the string element.
func CellInline(ref string, inner string) string {
	return fmt.Sprintf(`<c r="%s" t="inlineStr"><is>%s</is></c>`, ref, inner)
}

// CellError is a cell that holds an error value.
func CellError(ref string, value string) string {
	return fmt.Sprintf(`<c r="%s" t="e"><v>%s</v></c>`, ref, value)
}

// DefaultStyles has four cell styles: general (0), the built-in date format 14 (1), a custom
// date format (2) and the built-in date and time format 22 (3).
const DefaultStyles = `<numFmts count="1"><numFmt numFmtId="164" formatCode="yyyy\-mm\-dd"/></numFmts>` +
	`<cellXfs count="4"><xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="164"/><xf numFmtId="22"/></cellXfs>`

// Sheet is a worksheet. Rows is the inside of sheetData, and State "hidden" hides the sheet.
type Sheet struct {
	Name  string
	Rows  string
	State string
}

// XLSX describes a workbook. Shared holds the inside of each shared string item.
type XLSX struct {
	Sheets   []Sheet
	Shared   []string
	Styles   string
	Date1904 bool
	Extra    []Part
}

// File writes the package.
func (x XLSX) File() []byte {
	styles := x.Styles
	if styles == "" {
		styles = DefaultStyles
	}

	var sheets strings.Builder
	var rels [][2]string
	parts := []Part{{Name: "[Content_Types].xml", Body: xmlHeader + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`}}
	for i, sheet := range x.Sheets {
		state := ""
		if sheet.State != "" {
			state = ` state="` + sheet.State + `"`
		}
		fmt.Fprintf(&sheets, `<sheet name="%s" sheetId="%d"%s r:id="rId%d"/>`, sheet.Name, i+1, state, i+1)
		rels = append(rels, [2]string{"worksheet", fmt.Sprintf("worksheets/sheet%d.xml", i+1)})
		parts = append(parts, Part{
			Name: fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1),
			Body: xmlHeader + `<worksheet ` + sheetNamespaces + `><sheetData>` + sheet.Rows + `</sheetData></worksheet>`,
		})
	}
	rels = append(rels, [2]string{"styles", "styles.xml"})
	parts = append(parts, Part{Name: "xl/styles.xml", Body: xmlHeader + `<styleSheet ` + sheetNamespaces + `>` + styles + `</styleSheet>`})

	if len(x.Shared) > 0 {
		var table strings.Builder
		for _, item := range x.Shared {
			table.WriteString(`<si>` + item + `</si>`)
		}
		rels = append(rels, [2]string{"sharedStrings", "sharedStrings.xml"})
		parts = append(parts, Part{Name: "xl/sharedStrings.xml", Body: xmlHeader + `<sst ` + sheetNamespaces + `>` + table.String() + `</sst>`})
	}

	date1904 := ""
	if x.Date1904 {
		date1904 = `<workbookPr date1904="1"/>`
	}
	parts = append(parts,
		Part{Name: "_rels/.rels", Body: Relationships([2]string{"officeDocument", "xl/workbook.xml"})},
		Part{Name: "xl/_rels/workbook.xml.rels", Body: Relationships(rels...)},
		Part{Name: "xl/workbook.xml", Body: xmlHeader + `<workbook ` + sheetNamespaces + `>` + date1904 + `<sheets>` + sheets.String() + `</sheets></workbook>`},
	)

	return Zip(append(parts, x.Extra...)...)
}
