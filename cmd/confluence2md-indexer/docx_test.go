package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/gkoos/confluence2md-indexer/internal/extract/office/officetest"
)

// TestTheCommandIndexesAndFindsWordDocuments goes through the wiring the released binary has:
// the reader is registered by the command's imports, not by the test.
func TestTheCommandIndexesAndFindsWordDocuments(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")

	root := t.TempDir()
	guide := officetest.DOCX{
		Styles: officetest.Style("Cim1", "Cím 1", "", 0) + officetest.Style("Cim2", "Cím 2", "Cim1", 1),
		Body: officetest.P("Cim1", "Deployment") + officetest.P("", "how the release goes out") +
			officetest.P("Cim2", "Rollback") + officetest.P("", "restore the previous release"),
	}.File()
	if err := os.WriteFile(filepath.Join(root, "guide.docx"), guide, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "locked.docx"), append([]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}, make([]byte, 600)...), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	db := filepath.Join(t.TempDir(), "index.db")

	exit, out := run(t, "index", "--source", "docs="+root, "--db", db, "--json")
	var indexed struct {
		Documents struct {
			Inserted int `json:"inserted"`
		} `json:"documents"`
		Sources []struct {
			SkipReasons map[string]int `json:"skipReasons"`
		} `json:"sources"`
	}
	if exit != 0 || json.Unmarshal([]byte(out), &indexed) != nil {
		t.Fatalf("index exit = %d, output:\n%s", exit, out)
	}
	if indexed.Documents.Inserted != 1 || indexed.Sources[0].SkipReasons["unsupported"] != 1 {
		t.Fatalf("index = %+v, want the document indexed and the old binary file reported", indexed)
	}

	// The breadcrumb is searchable: "Rollback" appears only in the heading path of a section.
	exit, out = run(t, "query", "--db", db, "--q", "Rollback", "--mode", "lexical", "--json")
	var found struct {
		Results []struct {
			DocumentID string `json:"documentId"`
			Title      string `json:"title"`
		} `json:"results"`
	}
	if exit != 0 || json.Unmarshal([]byte(out), &found) != nil {
		t.Fatalf("query exit = %d, output:\n%s", exit, out)
	}
	if len(found.Results) == 0 || found.Results[0].DocumentID != "docs/guide.docx" || found.Results[0].Title != "Deployment" {
		t.Fatalf("results = %+v, want the Word document with its first heading as the title", found.Results)
	}
}
