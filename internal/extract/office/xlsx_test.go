package office

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
	"github.com/gkoos/confluence2md-indexer/internal/extract/office/officetest"
)

func readXLSX(t *testing.T, data []byte) (extract.Result, error) {
	t.Helper()

	return readWith(t, XLSX{}, data)
}

func TestXLSXReadsEveryKindOfCellOneLinePerRow(t *testing.T) {
	data := officetest.XLSX{
		Shared: []string{"<t>Name</t>", "<r><t>Hel</t></r><r><t>lo</t></r><rPh sb=\"0\" eb=\"1\"><t>PHONETIC</t></rPh>"},
		Sheets: []officetest.Sheet{{Name: "People", Rows: officetest.Row(officetest.CellShared("A1", 0), officetest.CellShared("B1", 1), officetest.CellNumber("C1", "42", 0)) +
			officetest.Row(officetest.CellBool("A2", "1"), officetest.CellBool("B2", "0"), officetest.CellFormula("C2", "A1&amp;B1", "NameHello"), officetest.CellInline("D2", "<r><t>in</t></r><r><t>line</t></r>")) +
			officetest.Row(officetest.CellError("A3", "#DIV/0!"), officetest.CellNumber("B3", "", 0)) +
			officetest.Row(officetest.CellNumber("A4", "3.14", 0))}},
	}.File()

	result, err := readXLSX(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, "People"); got != "Name\tHello\t42\nTRUE\tFALSE\tNameHello\tinline\n3.14" {
		t.Fatalf("text = %q, want rich text joined, phonetics and errors left out, and rows without values skipped", got)
	}
	if result.Title != "" {
		t.Fatalf("title = %q, a workbook takes its title from the file name", result.Title)
	}
}

func TestXLSXSheetsKeepTheirNamesAndHiddenOnesAreSkipped(t *testing.T) {
	cell := officetest.Row(officetest.CellNumber("A1", "1", 0))
	data := officetest.XLSX{Sheets: []officetest.Sheet{
		{Name: "Visible", Rows: cell},
		{Name: "Secret", Rows: officetest.Row(officetest.CellInline("A1", "<t>hidden words</t>")), State: "hidden"},
		{Name: "Deep", Rows: officetest.Row(officetest.CellInline("A1", "<t>very hidden words</t>")), State: "veryHidden"},
		{Name: "Last", Rows: cell},
	}}.File()

	result, err := readXLSX(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	names := make([]string, len(result.Sections))
	for i, section := range result.Sections {
		names[i] = section.Breadcrumb
	}
	if fmt.Sprint(names) != "[Visible Last]" || strings.Contains(fmt.Sprint(result.Sections), "hidden words") {
		t.Fatalf("sections = %+v", result.Sections)
	}
}

func TestXLSXDatesAreReadAsDatesAndNotAsSerialNumbers(t *testing.T) {
	rows := officetest.Row(
		officetest.CellNumber("A1", "46354", 1),
		officetest.CellNumber("B1", "46354", 2),
		officetest.CellNumber("C1", "46354.5", 3),
		officetest.CellNumber("D1", "0.75", 3),
		officetest.CellNumber("E1", "46354", 0),
	)

	result, err := readXLSX(t, officetest.XLSX{Sheets: []officetest.Sheet{{Name: "D", Rows: rows}}}.File())
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, "D"); got != "2026-11-28\t2026-11-28\t2026-11-28 12:00:00\t18:00:00\t46354" {
		t.Fatalf("text = %q, want a number in a date style shown as a date and a plain number left alone", got)
	}
}

func TestXLSXDate1904Workbook(t *testing.T) {
	data := officetest.XLSX{Date1904: true, Sheets: []officetest.Sheet{{Name: "D", Rows: officetest.Row(officetest.CellNumber("A1", "0", 1), officetest.CellNumber("B1", "1462", 1))}}}.File()

	result, err := readXLSX(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := sectionOf(t, result, "D"); got != "1904-01-01\t1908-01-02" {
		t.Fatalf("text = %q, want the dates counted from 1904", got)
	}
}

func TestExcelDate(t *testing.T) {
	for _, tc := range []struct {
		serial   float64
		date1904 bool
		want     string
		ok       bool
	}{
		{1, false, "1900-01-01", true},
		{59, false, "1900-02-28", true},
		{61, false, "1900-03-01", true},
		{36526, false, "2000-01-01", true},
		{46354, false, "2026-11-28", true},
		{46354.25, false, "2026-11-28 06:00:00", true},
		{0.5, false, "12:00:00", true},
		{0.999999, false, "1900-01-01", true},
		{-1, false, "", false},
		{3000000, false, "", false},
		{0, true, "1904-01-01", true},
	} {
		got, ok := excelDate(tc.serial, tc.date1904)
		if got != tc.want || ok != tc.ok {
			t.Errorf("excelDate(%v, %v) = %q, %v, want %q, %v", tc.serial, tc.date1904, got, ok, tc.want, tc.ok)
		}
	}
}

func TestIsDateFormatCode(t *testing.T) {
	for code, want := range map[string]bool{
		"yyyy-mm-dd":              true,
		"yyyy\\-mm\\-dd":          true,
		"dd/mm/yy":                true,
		"[$-409]d-mmm-yy":         true,
		"[h]:mm:ss":               true,
		"mm/dd/yyyy hh:mm AM/PM":  true,
		"h:mm":                    true,
		"General":                 false,
		"0.00":                    false,
		"#,##0.00":                false,
		"0.0E+00":                 false,
		"@":                       false,
		`0.00"m"`:                 false,
		`0 "days"`:                false,
		"[Red]0.00":               false,
		`#,##0\ \d`:               false,
		`0.00_);[Red](0.00)`:      false,
		`"Total: "0`:              false,
		"[>=100][Red]0;[Blue]0.0": false,
	} {
		if got := isDateFormatCode(code); got != want {
			t.Errorf("isDateFormatCode(%q) = %v, want %v", code, got, want)
		}
	}
}

func TestXLSXStopsAtTheCellLimitAndSaysSo(t *testing.T) {
	saved := maxCells
	t.Cleanup(func() { maxCells = saved })
	maxCells = 5

	rows := officetest.Row(officetest.CellNumber("A1", "1", 0), officetest.CellNumber("B1", "2", 0), officetest.CellNumber("C1", "3", 0)) +
		officetest.Row(officetest.CellNumber("A2", "4", 0), officetest.CellNumber("B2", "5", 0), officetest.CellNumber("C2", "6", 0), officetest.CellNumber("D2", "7", 0))
	data := officetest.XLSX{Sheets: []officetest.Sheet{
		{Name: "Big", Rows: rows},
		{Name: "Never read", Rows: officetest.Row(officetest.CellNumber("A1", "99", 0))},
	}}.File()

	result, err := readXLSX(t, data)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if result.Partial == nil || result.Partial.Reason != extract.ReasonCellLimit {
		t.Fatalf("partial = %+v, want the cut reported", result.Partial)
	}
	if len(result.Sections) != 1 || result.Sections[0].Text != "1\t2\t3\n4\t5" {
		t.Fatalf("sections = %+v, want the cells up to the limit and no later sheet", result.Sections)
	}
}

func TestXLSXIgnoresASharedStringThatIsNotThere(t *testing.T) {
	data := officetest.XLSX{Shared: []string{"<t>one</t>"}, Sheets: []officetest.Sheet{{Name: "S", Rows: officetest.Row(officetest.CellShared("A1", 0), officetest.CellShared("B1", 7), officetest.CellShared("C1", -1))}}}.File()

	result, err := readXLSX(t, data)
	if err != nil || sectionOf(t, result, "S") != "one" {
		t.Fatalf("result = %+v, %v", result, err)
	}
}

func TestXLSXWithoutValuesHasNoText(t *testing.T) {
	data := officetest.XLSX{Sheets: []officetest.Sheet{{Name: "S", Rows: officetest.Row(officetest.CellNumber("A1", "", 0))}}}.File()

	if _, err := readXLSX(t, data); extract.ReasonOf(err) != extract.ReasonNoText {
		t.Fatalf("reason = %q (%v)", extract.ReasonOf(err), err)
	}
}

func TestXLSXThatIsReallyAWordDocumentIsUnsupported(t *testing.T) {
	data := officetest.DOCX{Body: officetest.P("", "words")}.File()

	if _, err := readXLSX(t, data); extract.ReasonOf(err) != extract.ReasonUnsupported {
		t.Fatalf("reason = %q (%v)", extract.ReasonOf(err), err)
	}
}

func TestXLSXThatNestsTooDeeplyIsRejected(t *testing.T) {
	rows := strings.Repeat("<row>", 2000) + strings.Repeat("</row>", 2000)

	data := officetest.XLSX{Sheets: []officetest.Sheet{{Name: "S", Rows: rows}}}.File()
	if _, err := readXLSX(t, data); extract.ReasonOf(err) != extract.ReasonCorrupt || !strings.Contains(fmt.Sprint(err), "nests deeper") {
		t.Fatalf("reason = %q (%v)", extract.ReasonOf(err), err)
	}
}
