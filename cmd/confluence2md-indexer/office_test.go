package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/gkoos/confluence2md-indexer/internal/extract/doc/doctest"
	"github.com/gkoos/confluence2md-indexer/internal/extract/office/officetest"
)

// TestTheCommandIndexesEveryOfficeFormat goes through the wiring the released binary has: the
// readers are registered by the command's imports, not by the test.
func TestTheCommandIndexesEveryOfficeFormat(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")

	root := t.TempDir()
	files := map[string][]byte{
		"note.md": []byte("# Note\n\nmarkdownonlyword"),
		"guide.docx": officetest.DOCX{
			Styles: officetest.Style("Cim1", "Cím 1", "", 0) + officetest.Style("Cim2", "Cím 2", "Cim1", 1),
			Body: officetest.P("Cim1", "Deployment") + officetest.P("", "docxbodyword") +
				officetest.P("Cim2", "Rollback") + officetest.P("", "restore the previous release"),
		}.File(),
		"memo.odt": officetest.ODT{Body: officetest.OH(1, "Policies") + officetest.OP("odtbodyword")}.File(),
		"deck.pptx": officetest.PPTX{Slides: []officetest.Slide{
			{Shapes: officetest.SlideTitle("Roadmap") + officetest.SlideText("pptxbodyword")},
			{Shapes: officetest.SlideText("second slide"), Notes: officetest.SlidePlaceholder("body", "speakernotesword")},
		}}.File(),
		"sheet.xlsx": officetest.XLSX{
			Shared: []string{"<t>xlsxbodyword</t>"},
			Sheets: []officetest.Sheet{{Name: "Budget", Rows: officetest.Row(officetest.CellShared("A1", 0), officetest.CellNumber("B1", "46354", 1))}},
		}.File(),
		"letter.rtf":  []byte(`{\rtf1\ansi{\fonttbl{\f0 Arial;}}rtfbodyword caf\'e9\par}`),
		"old.doc":     doctest.Doc{Main: "docbodyword\r", Footnotes: "docnoteword\r", Pad: 5000}.File(),
		"locked.docx": append([]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}, make([]byte, 600)...),
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), content, 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	db := filepath.Join(t.TempDir(), "index.db")
	index := []string{"index", "--source", "docs=" + root, "--db", db, "--json"}

	type indexOutput struct {
		Documents struct {
			Inserted int `json:"inserted"`
			Skipped  int `json:"skipped"`
		} `json:"documents"`
		Sources []struct {
			SkipReasons map[string]int `json:"skipReasons"`
		} `json:"sources"`
	}

	exit, out := run(t, index...)
	var first indexOutput
	if exit != 0 || json.Unmarshal([]byte(out), &first) != nil {
		t.Fatalf("index exit = %d, output:\n%s", exit, out)
	}
	if first.Documents.Inserted != 7 || first.Sources[0].SkipReasons["unsupported"] != 1 {
		t.Fatalf("first run = %+v, want the six documents indexed and the old binary file reported", first)
	}

	exit, out = run(t, index...)
	var second indexOutput
	if exit != 0 || json.Unmarshal([]byte(out), &second) != nil || second.Documents.Inserted != 0 || second.Documents.Skipped != 7 {
		t.Fatalf("second run (exit %d) = %+v, want every document kept", exit, second)
	}

	// Each word occurs in one document only; "Rollback", "Budget" and "Notes" occur only in the
	// heading path, the sheet name and the notes label, which is where breadcrumbs live.
	for word, want := range map[string]string{
		"markdownonlyword": "docs/note.md",
		"docxbodyword":     "docs/guide.docx",
		"Rollback":         "docs/guide.docx",
		"odtbodyword":      "docs/memo.odt",
		"pptxbodyword":     "docs/deck.pptx",
		"speakernotesword": "docs/deck.pptx",
		"Notes":            "docs/deck.pptx",
		"xlsxbodyword":     "docs/sheet.xlsx",
		"rtfbodyword":      "docs/letter.rtf",
		"docbodyword":      "docs/old.doc",
		"docnoteword":      "docs/old.doc",
		"Footnotes":        "docs/old.doc",
		"Budget":           "docs/sheet.xlsx",
		"2026":             "docs/sheet.xlsx",
	} {
		exit, out = run(t, "query", "--db", db, "--q", word, "--mode", "lexical", "--json")
		var found struct {
			Results []struct {
				DocumentID string `json:"documentId"`
				SourceType string `json:"sourceType"`
			} `json:"results"`
		}
		if exit != 0 || json.Unmarshal([]byte(out), &found) != nil {
			t.Fatalf("query %q exit = %d, output:\n%s", word, exit, out)
		}
		if len(found.Results) == 0 || found.Results[0].DocumentID != want || found.Results[0].SourceType != "files" {
			t.Fatalf("query %q results = %+v, want %s first", word, found.Results, want)
		}
	}
}
