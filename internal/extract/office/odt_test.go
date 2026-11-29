package office

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
	"github.com/gkoos/confluence2md-indexer/internal/extract/office/officetest"
)

func readODT(t *testing.T, data []byte) (extract.Result, error) {
	t.Helper()

	return readWith(t, ODT{}, data)
}

func TestODTHeadingsBecomeBreadcrumbs(t *testing.T) {
	data := officetest.ODT{Body: officetest.OP("before the first heading") +
		officetest.OH(1, "Deployment") + officetest.OP("how it goes out") +
		officetest.OH(2, "Rollback") + officetest.OP("restore the previous release") +
		officetest.OH(1, "Appendix") + officetest.OP("glossary")}.File()

	result, err := readODT(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	want := []extract.Section{
		{Breadcrumb: "", Text: "before the first heading"},
		{Breadcrumb: "Deployment", Text: "Deployment\nhow it goes out"},
		{Breadcrumb: "Deployment > Rollback", Text: "Rollback\nrestore the previous release"},
		{Breadcrumb: "Appendix", Text: "Appendix\nglossary"},
	}
	if fmt.Sprint(result.Sections) != fmt.Sprint(want) {
		t.Fatalf("sections = %+v\nwant      %+v", result.Sections, want)
	}
	if result.Title != "Deployment" {
		t.Fatalf("title = %q, want the first heading when there is no title", result.Title)
	}
}

func TestODTTitleComesFromTheMetadata(t *testing.T) {
	result, err := readODT(t, officetest.ODT{Title: " Release   Guide ", Body: officetest.OH(1, "Overview") + officetest.OP("x")}.File())
	if err != nil || result.Title != "Release Guide" {
		t.Fatalf("title = %q, %v", result.Title, err)
	}
}

func TestODTWhiteSpaceFollowsTheStandard(t *testing.T) {
	body := officetest.OP("one <text:span>two</text:span>\n      three<text:s text:c=\"3\"/>four<text:tab/>five<text:line-break/>six")

	result, err := readODT(t, officetest.ODT{Body: body}.File())
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, ""); got != "one two three   four\tfive\nsix" {
		t.Fatalf("text = %q, want runs of white space collapsed and the explicit ones kept", got)
	}
}

func TestODTSpaceCountsAreBoundedForTheWholeDocument(t *testing.T) {
	content := `<office:document-content ` + officetest.ODFNamespaces + `><office:body><office:text><text:p>` +
		strings.Repeat(`<text:s text:c="1000"/>`, 5000) + `</text:p></office:text></office:body></office:document-content>`

	walker := &odfWalker{body: &outline{}}
	walker.x = newReader(context.Background(), strings.NewReader(content))
	if err := walker.walk(); err != nil {
		t.Fatal(err)
	}
	if walker.expanded > maxExpandedSpaces+5000 {
		t.Fatalf("expanded %d spaces, want at most %d", walker.expanded, maxExpandedSpaces)
	}
}

func TestODTTablesBecomeOneLinePerRow(t *testing.T) {
	body := officetest.OP("before") + officetest.OTable([]string{"Name", "Role"}, []string{"Ann", "Admin"}) + officetest.OP("after")

	result, err := readODT(t, officetest.ODT{Body: body}.File())
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, ""); got != "before\nName\tRole\nAnn\tAdmin\nafter" {
		t.Fatalf("text = %q", got)
	}
}

func TestODTLeavesOutDeletionsCommentsAndGeneratedIndexes(t *testing.T) {
	body := `<text:tracked-changes><text:changed-region><text:deletion>` + officetest.OP("deleted text") + `</text:deletion></text:changed-region></text:tracked-changes>` +
		`<text:table-of-content><text:index-body>` + officetest.OP("TOC ENTRY") + `</text:index-body></text:table-of-content>` +
		officetest.OP(`kept <office:annotation><dc:creator>A</dc:creator>`+officetest.OP("comment text")+`</office:annotation>after`)

	result, err := readODT(t, officetest.ODT{Body: body}.File())
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, ""); got != "kept after" {
		t.Fatalf("text = %q, want only the text that is in the document", got)
	}
}

func TestODTFootnotesFollowUnderOneHeading(t *testing.T) {
	note := `<text:note text:note-class="footnote"><text:note-citation>1</text:note-citation><text:note-body>` + officetest.OP("the source") + `</text:note-body></text:note>`
	inCell := `<table:table><table:table-row><table:table-cell>` + officetest.OP("cell"+strings.ReplaceAll(note, "the source", "the cell source")) + `</table:table-cell></table:table-row></table:table>`
	body := officetest.OH(1, "Chapter") + officetest.OP("claim"+note+" more") + inCell

	result, err := readODT(t, officetest.ODT{Body: body}.File())
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, "Chapter"); got != "Chapter\nclaim more\ncell" {
		t.Fatalf("chapter = %q, the citation and the note text must stay out", got)
	}
	if got := sectionOf(t, result, "Footnotes"); got != "Footnotes\nthe source\nthe cell source" {
		t.Fatalf("notes = %q", got)
	}
}

func TestODTTextBoxesAreRead(t *testing.T) {
	body := officetest.OP(`<draw:frame><draw:text-box>` + officetest.OP("boxed") + `</draw:text-box></draw:frame>after`)

	result, err := readODT(t, officetest.ODT{Body: body}.File())
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, ""); got != "boxed\nafter" {
		t.Fatalf("text = %q", got)
	}
}

func TestODTThatIsAnotherKindOfDocumentIsUnsupported(t *testing.T) {
	data := officetest.ODT{Mimetype: "application/vnd.oasis.opendocument.spreadsheet", Body: officetest.OP("cells")}.File()

	if _, err := readODT(t, data); extract.ReasonOf(err) != extract.ReasonUnsupported {
		t.Fatalf("reason = %q (%v), want %q", extract.ReasonOf(err), err, extract.ReasonUnsupported)
	}

	if _, err := readODT(t, officetest.Zip(officetest.Part{Name: "other.txt", Body: "x"})); extract.ReasonOf(err) != extract.ReasonUnsupported {
		t.Fatalf("reason = %q (%v), want a package without content to be %q", extract.ReasonOf(err), err, extract.ReasonUnsupported)
	}
}

func TestODTWithEncryptedContentIsReportedAsEncrypted(t *testing.T) {
	_, err := readODT(t, officetest.ODT{Encrypted: true, Body: officetest.OP("hidden")}.File())
	if extract.ReasonOf(err) != extract.ReasonEncrypted {
		t.Fatalf("reason = %q (%v), want %q", extract.ReasonOf(err), err, extract.ReasonEncrypted)
	}
}

func TestODTWithoutTextHasNoText(t *testing.T) {
	_, err := readODT(t, officetest.ODT{Body: officetest.OP("   ")}.File())
	if extract.ReasonOf(err) != extract.ReasonNoText {
		t.Fatalf("reason = %q (%v)", extract.ReasonOf(err), err)
	}
}

func TestODTThatNestsTooDeeplyIsRejected(t *testing.T) {
	data := officetest.ODT{Body: strings.Repeat("<text:p>", 2000) + "deep" + strings.Repeat("</text:p>", 2000)}.File()

	if _, err := readODT(t, data); extract.ReasonOf(err) != extract.ReasonCorrupt || !strings.Contains(fmt.Sprint(err), "nests deeper") {
		t.Fatalf("reason = %q (%v)", extract.ReasonOf(err), err)
	}
}
