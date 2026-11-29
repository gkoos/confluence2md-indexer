package office

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
	"github.com/gkoos/confluence2md-indexer/internal/extract/office/officetest"
)

func readPPTX(t *testing.T, data []byte) (extract.Result, error) {
	t.Helper()

	return readWith(t, PPTX{}, data)
}

func TestPPTXSlidesFollowThePresentationOrderNotTheFileNames(t *testing.T) {
	data := officetest.PPTX{
		Slides: []officetest.Slide{
			{Shapes: officetest.SlideText("stored first")},
			{Shapes: officetest.SlideText("stored second")},
			{Shapes: officetest.SlideText("stored third")},
		},
		Order: []int{3, 1, 2},
	}.File()

	result, err := readPPTX(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	want := []extract.Section{
		{Breadcrumb: "Slide 1", Text: "stored third"},
		{Breadcrumb: "Slide 2", Text: "stored first"},
		{Breadcrumb: "Slide 3", Text: "stored second"},
	}
	if fmt.Sprint(result.Sections) != fmt.Sprint(want) {
		t.Fatalf("sections = %+v\nwant      %+v", result.Sections, want)
	}
}

func TestPPTXLeavesOutWhatRepeatsOnEverySlide(t *testing.T) {
	shapes := officetest.SlideTitle("Roadmap") + officetest.SlideText("first point", "second point") +
		officetest.SlidePlaceholder("ftr", "Confidential footer") + officetest.SlidePlaceholder("dt", "28 November") +
		officetest.SlideField("sldNum")
	data := officetest.PPTX{Slides: []officetest.Slide{{Shapes: shapes}}}.File()

	result, err := readPPTX(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, "Slide 1"); got != "Roadmap\nfirst point\nsecond point" {
		t.Fatalf("text = %q", got)
	}
	if result.Title != "Roadmap" {
		t.Fatalf("title = %q, want the first slide's title when there is no document title", result.Title)
	}
}

func TestPPTXTitleFromTheDocumentPropertiesWins(t *testing.T) {
	data := officetest.PPTX{Title: "Quarterly plan", Slides: []officetest.Slide{{Shapes: officetest.SlideTitle("Roadmap")}}}.File()

	if result, err := readPPTX(t, data); err != nil || result.Title != "Quarterly plan" {
		t.Fatalf("title = %q, %v", result.Title, err)
	}
}

func TestPPTXNotesFollowTheirSlide(t *testing.T) {
	notes := officetest.SlidePlaceholder("sldImg") + officetest.SlidePlaceholder("body", "say this out loud") + officetest.SlideField("sldNum")
	data := officetest.PPTX{Slides: []officetest.Slide{
		{Shapes: officetest.SlideText("one")},
		{Shapes: officetest.SlideText("two"), Notes: notes},
	}}.File()

	result, err := readPPTX(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(result.Sections) != 3 || result.Sections[1].Breadcrumb != "Slide 2" || result.Sections[2].Breadcrumb != "Slide 2 > Notes" {
		t.Fatalf("sections = %+v", result.Sections)
	}
	if got := result.Sections[2].Text; got != "say this out loud" {
		t.Fatalf("notes = %q, want the number and the image placeholder left out", got)
	}
}

func TestPPTXTablesAndBreaks(t *testing.T) {
	shapes := officetest.SlideTable([]string{"Quarter", "Plan"}, []string{"Q1", "Ship"}) +
		`<p:sp><p:txBody><a:p><a:r><a:t>line one</a:t></a:r><a:br/><a:r><a:t>line two</a:t></a:r></a:p></p:txBody></p:sp>`
	data := officetest.PPTX{Slides: []officetest.Slide{{Shapes: shapes}}}.File()

	result, err := readPPTX(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, "Slide 1"); got != "Quarter\tPlan\nQ1\tShip\nline one\nline two" {
		t.Fatalf("text = %q", got)
	}
}

func TestPPTXEmptySlidesAreSkippedAndABlankDeckHasNoText(t *testing.T) {
	data := officetest.PPTX{Slides: []officetest.Slide{{Shapes: officetest.SlideText("")}, {Shapes: officetest.SlideText("content")}}}.File()

	result, err := readPPTX(t, data)
	if err != nil || len(result.Sections) != 1 || result.Sections[0].Breadcrumb != "Slide 2" {
		t.Fatalf("result = %+v, %v, want the numbering to follow the position of the slide", result, err)
	}

	blank := officetest.PPTX{Slides: []officetest.Slide{{Shapes: officetest.SlideText("")}}}.File()
	if _, err := readPPTX(t, blank); extract.ReasonOf(err) != extract.ReasonNoText {
		t.Fatalf("reason = %q (%v)", extract.ReasonOf(err), err)
	}
}

func TestPPTXThatIsReallyAnotherPackageIsUnsupported(t *testing.T) {
	data := officetest.XLSX{Sheets: []officetest.Sheet{{Name: "S", Rows: officetest.Row(officetest.CellNumber("A1", "1", 0))}}}.File()

	if _, err := readPPTX(t, data); extract.ReasonOf(err) != extract.ReasonUnsupported {
		t.Fatalf("reason = %q (%v)", extract.ReasonOf(err), err)
	}
}

func TestPPTXThatNestsTooDeeplyIsRejected(t *testing.T) {
	data := officetest.PPTX{Slides: []officetest.Slide{{Shapes: strings.Repeat("<p:sp>", 2000) + strings.Repeat("</p:sp>", 2000)}}}.File()

	if _, err := readPPTX(t, data); extract.ReasonOf(err) != extract.ReasonCorrupt || !strings.Contains(fmt.Sprint(err), "nests deeper") {
		t.Fatalf("reason = %q (%v)", extract.ReasonOf(err), err)
	}
}
