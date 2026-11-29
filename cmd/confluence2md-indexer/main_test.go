//go:build !nopdf

package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/gkoos/confluence2md-indexer/internal/cli"
	"github.com/gkoos/confluence2md-indexer/internal/extract/pdf/pdftest"
)

// run executes the command the way main does and returns what it printed.
func run(t *testing.T, args ...string) (int, string) {
	t.Helper()

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	original := os.Stdout
	os.Stdout = writer

	exit := cli.NewApp().Run(args)

	os.Stdout = original
	_ = writer.Close()
	out, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}

	return exit, string(out)
}

// TestTheCommandIndexesAndFindsPDFs goes through the same wiring the released binary has: the
// PDF reader is registered by the command's imports, not by the test.
func TestTheCommandIndexesAndFindsPDFs(t *testing.T) {
	cache := t.TempDir()
	for _, name := range []string{"LocalAppData", "XDG_CACHE_HOME", "HOME"} {
		t.Setenv(name, cache)
	}
	t.Setenv("OPENAI_API_KEY", "")

	root := t.TempDir()
	files := map[string][]byte{
		"guide.pdf":  pdftest.Build("installation steps for the gateway", "troubleshooting the gateway uplink"),
		"locked.pdf": pdftest.BuildEncrypted("secret", "hidden words"),
		"note.md":    []byte("# Note\n\nplain markdown about gateways"),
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
	if first.Documents.Inserted != 2 || len(first.Sources) != 1 || first.Sources[0].SkipReasons["encrypted"] != 1 {
		t.Fatalf("first run = %+v, want the PDF and the note indexed and the locked PDF reported", first)
	}

	exit, out = run(t, index...)
	var second indexOutput
	if exit != 0 || json.Unmarshal([]byte(out), &second) != nil {
		t.Fatalf("second index exit = %d, output:\n%s", exit, out)
	}
	if second.Documents.Inserted != 0 || second.Documents.Skipped != 2 {
		t.Fatalf("second run = %+v, want both documents kept", second)
	}

	exit, out = run(t, "query", "--db", db, "--q", "uplink", "--mode", "lexical", "--json")
	var found struct {
		Results []struct {
			DocumentID string `json:"documentId"`
			Title      string `json:"title"`
			SourceType string `json:"sourceType"`
		} `json:"results"`
	}
	if exit != 0 || json.Unmarshal([]byte(out), &found) != nil {
		t.Fatalf("query exit = %d, output:\n%s", exit, out)
	}
	if len(found.Results) != 1 || found.Results[0].DocumentID != "docs/guide.pdf" || found.Results[0].Title != "guide" || found.Results[0].SourceType != "files" {
		t.Fatalf("results = %+v, want the PDF page that holds the word", found.Results)
	}
}
