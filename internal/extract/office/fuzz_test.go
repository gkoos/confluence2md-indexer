package office_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
	"github.com/gkoos/confluence2md-indexer/internal/extract/office"
	"github.com/gkoos/confluence2md-indexer/internal/extract/office/officetest"
)

// FuzzXMLBodies puts arbitrary text where each format keeps its content, inside a package
// that is otherwise valid, so the fuzzer gets past the zip layer and into the XML readers.
func FuzzXMLBodies(f *testing.F) {
	f.Add(`<text:p>text</text:p><w:p><w:r><w:t>text</w:t></w:r></w:p>`)
	f.Add(`<a:p><a:r><a:t>text</a:t></a:r></a:p><c r="A1" t="s"><v>0</v></c>`)
	f.Add(`<text:list><text:list-item><text:p>x</text:p></text:list-item></text:list>`)
	f.Add(`<w:tbl><w:tr><w:tc><w:p/></w:tc></w:tr></w:tbl>` + `<row><c r="B2"><v>1</v></c></row>`)
	f.Add(`<!DOCTYPE x [<!ENTITY a "aaaa">]><x>&a;&a;</x>`)

	f.Fuzz(func(t *testing.T, body string) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		documents := map[extract.Extractor][]byte{
			office.DOCX{}: officetest.DOCX{Body: body}.File(),
			office.ODT{}:  officetest.ODT{Body: body}.File(),
			office.PPTX{}: officetest.PPTX{Slides: []officetest.Slide{{Shapes: body, Notes: body}}}.File(),
			office.XLSX{}: officetest.XLSX{Shared: []string{body}, Sheets: []officetest.Sheet{{Name: "S", Rows: body}}}.File(),
		}
		for reader, data := range documents {
			_, _ = reader.Extract(ctx, bytes.NewReader(data), int64(len(data)))
		}
	})
}

// FuzzPackages feeds arbitrary bytes to every package reader. The zip, relationship and XML
// code is shared, so one target covers it. A reader may fail, but it must neither panic nor
// run past its deadline.
func FuzzPackages(f *testing.F) {
	f.Add(officetest.DOCX{Body: officetest.P("", "text")}.File())
	f.Add(officetest.ODT{Body: officetest.OH(1, "Title") + officetest.OP("text")}.File())
	f.Add(officetest.PPTX{Slides: []officetest.Slide{{Shapes: officetest.SlideTitle("Title") + officetest.SlideText("text")}}}.File())
	f.Add(officetest.XLSX{
		Shared: []string{"<t>text</t>"},
		Sheets: []officetest.Sheet{{Name: "Sheet", Rows: officetest.Row(officetest.CellShared("A1", 0))}},
	}.File())
	f.Add([]byte("PK\x03\x04"))
	f.Add([]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1})

	readers := []extract.Extractor{office.DOCX{}, office.ODT{}, office.PPTX{}, office.XLSX{}}

	f.Fuzz(func(t *testing.T, data []byte) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		for _, reader := range readers {
			_, _ = reader.Extract(ctx, bytes.NewReader(data), int64(len(data)))
		}
	})
}
