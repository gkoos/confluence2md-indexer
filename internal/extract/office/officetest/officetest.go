// Package officetest builds small Office and OpenDocument files for tests, so no binary
// document has to be committed.
package officetest

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
)

// Part is one file of a zip package.
type Part struct {
	Name string
	Body string
}

// Zip writes parts into a deflated zip archive.
func Zip(parts ...Part) []byte {
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	for _, part := range parts {
		file, err := writer.Create(part.Name)
		if err != nil {
			panic(err)
		}
		if _, err := file.Write([]byte(part.Body)); err != nil {
			panic(err)
		}
	}
	if err := writer.Close(); err != nil {
		panic(err)
	}

	return out.Bytes()
}

const (
	// WordNamespaces declares the prefixes the Word fixtures use.
	WordNamespaces = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` +
		`xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006" ` +
		`xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math"`

	xmlHeader      = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	relationshipNS = "http://schemas.openxmlformats.org/package/2006/relationships"
	typeBase       = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
)

// Relationships writes a relationships file from kind, target pairs.
func Relationships(pairs ...[2]string) string {
	var out strings.Builder
	out.WriteString(xmlHeader + `<Relationships xmlns="` + relationshipNS + `">`)
	for i, pair := range pairs {
		kind := pair[0]
		if !strings.Contains(kind, "/") {
			kind = typeBase + kind
		}
		fmt.Fprintf(&out, `<Relationship Id="rId%d" Type="%s" Target="%s"/>`, i+1, kind, pair[1])
	}
	out.WriteString(`</Relationships>`)

	return out.String()
}

// CoreProperties writes a document properties part that carries a title.
func CoreProperties(title string) string {
	return xmlHeader + `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" ` +
		`xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>` + title + `</dc:title></cp:coreProperties>`
}

// Run is a Word run with text.
func Run(text string) string {
	return `<w:r><w:t xml:space="preserve">` + text + `</w:t></w:r>`
}

// P is a Word paragraph in a style, with a single run. An empty style gives no style.
func P(style string, text string) string {
	properties := ""
	if style != "" {
		properties = `<w:pPr><w:pStyle w:val="` + style + `"/></w:pPr>`
	}

	return `<w:p>` + properties + Run(text) + `</w:p>`
}

// Style is a Word paragraph style. A negative outline level means none.
func Style(id, name, basedOn string, outline int) string {
	var out strings.Builder
	fmt.Fprintf(&out, `<w:style w:type="paragraph" w:styleId="%s"><w:name w:val="%s"/>`, id, name)
	if basedOn != "" {
		fmt.Fprintf(&out, `<w:basedOn w:val="%s"/>`, basedOn)
	}
	if outline >= 0 {
		fmt.Fprintf(&out, `<w:pPr><w:outlineLvl w:val="%d"/></w:pPr>`, outline)
	}
	out.WriteString(`</w:style>`)

	return out.String()
}

// DOCX describes a Word document. Each field is the inside of the element it names, and an
// empty one leaves the part out.
type DOCX struct {
	Body      string
	Styles    string
	Footnotes string
	Endnotes  string
	Title     string
	// Extra parts are added to the package, for example headers that must be ignored.
	Extra []Part
}

// File writes the package.
func (d DOCX) File() []byte {
	root := [][2]string{{"officeDocument", "word/document.xml"}}
	if d.Title != "" {
		root = append(root, [2]string{"http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties", "docProps/core.xml"})
	}

	var related [][2]string
	parts := []Part{{Name: "[Content_Types].xml", Body: xmlHeader + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`}}
	if d.Styles != "" {
		related = append(related, [2]string{"styles", "styles.xml"})
		parts = append(parts, Part{Name: "word/styles.xml", Body: xmlHeader + `<w:styles ` + WordNamespaces + `>` + d.Styles + `</w:styles>`})
	}
	if d.Footnotes != "" {
		related = append(related, [2]string{"footnotes", "footnotes.xml"})
		parts = append(parts, Part{Name: "word/footnotes.xml", Body: xmlHeader + `<w:footnotes ` + WordNamespaces + `>` + d.Footnotes + `</w:footnotes>`})
	}
	if d.Endnotes != "" {
		related = append(related, [2]string{"endnotes", "endnotes.xml"})
		parts = append(parts, Part{Name: "word/endnotes.xml", Body: xmlHeader + `<w:endnotes ` + WordNamespaces + `>` + d.Endnotes + `</w:endnotes>`})
	}

	parts = append(parts,
		Part{Name: "_rels/.rels", Body: Relationships(root...)},
		Part{Name: "word/_rels/document.xml.rels", Body: Relationships(related...)},
		Part{Name: "word/document.xml", Body: xmlHeader + `<w:document ` + WordNamespaces + `><w:body>` + d.Body + `</w:body></w:document>`},
	)
	if d.Title != "" {
		parts = append(parts, Part{Name: "docProps/core.xml", Body: CoreProperties(d.Title)})
	}

	return Zip(append(parts, d.Extra...)...)
}
