package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

// stubFormat reads the made-up ".stub" type: "breadcrumb|text" lines, with "ENCRYPTED" and
// "PARTIAL" bodies that make it fail or read in part the way real formats do.
type stubFormat struct{}

func (stubFormat) Extensions() []string { return []string{".stub"} }
func (stubFormat) MaxSize() int64       { return 1 << 20 }

func (stubFormat) Extract(_ context.Context, r io.ReaderAt, size int64) (extract.Result, error) {
	body := make([]byte, size)
	if _, err := r.ReadAt(body, 0); err != nil && !errors.Is(err, io.EOF) {
		return extract.Result{}, err
	}
	if string(body) == "ENCRYPTED" {
		return extract.Result{}, extract.Fail(extract.ReasonEncrypted, errors.New("password required"))
	}

	var result extract.Result
	for _, line := range strings.Split(string(body), "\n") {
		crumb, text, found := strings.Cut(line, "|")
		switch {
		case line == "PARTIAL":
			result.Partial = &extract.Partial{Reason: "pages failed", Missing: 2, Total: 5}
		case found:
			result.Sections = append(result.Sections, extract.Section{Breadcrumb: crumb, Text: text})
		}
	}

	return result, nil
}

func writeStubFolder(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	for name, body := range map[string]string{
		"good.stub":   "Page 1|fine words",
		"locked.stub": "ENCRYPTED",
		"cut.stub":    "Page 1|some words\nPARTIAL",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	return root
}

func TestIndexJSONReportsSkipReasonsAndPartialDocuments(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Cleanup(extract.Register(stubFormat{}))

	root := writeStubFolder(t)
	app := newTestApp(t)

	out := captureStdout(t, func() {
		if exit := app.Run([]string{"index", "--source", "docs=" + root, "--db", filepath.Join(t.TempDir(), "index.db"), "--json"}); exit != exitCodeOK {
			t.Fatalf("index exit code: %d", exit)
		}
	})

	var payload struct {
		Sources []struct {
			SkippedFiles     int            `json:"skippedFiles"`
			SkipReasons      map[string]int `json:"skipReasons"`
			PartialDocuments []struct {
				Path    string `json:"path"`
				Reason  string `json:"reason"`
				Missing int    `json:"missing"`
				Total   int    `json:"total"`
			} `json:"partialDocuments"`
		} `json:"sources"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	if len(payload.Sources) != 1 {
		t.Fatalf("sources = %d, want 1\n%s", len(payload.Sources), out)
	}

	source := payload.Sources[0]
	if source.SkippedFiles != 1 || source.SkipReasons["encrypted"] != 1 {
		t.Fatalf("skippedFiles = %d, skipReasons = %v, want the encrypted file counted with its reason", source.SkippedFiles, source.SkipReasons)
	}
	if len(source.PartialDocuments) != 1 || source.PartialDocuments[0].Path != "cut.stub" || source.PartialDocuments[0].Missing != 2 || source.PartialDocuments[0].Total != 5 {
		t.Fatalf("partialDocuments = %+v", source.PartialDocuments)
	}
}

func TestIndexTextOutputNamesSkipReasonsAndPartialDocuments(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Cleanup(extract.Register(stubFormat{}))

	root := writeStubFolder(t)
	app := newTestApp(t)

	out := captureStdout(t, func() {
		if exit := app.Run([]string{"index", "--source", "docs=" + root, "--db", filepath.Join(t.TempDir(), "index.db")}); exit != exitCodeOK {
			t.Fatalf("index exit code: %d", exit)
		}
	})

	for _, want := range []string{
		"source docs: 1 files skipped (1 encrypted)",
		"source docs: cut.stub was indexed in part (pages failed: 2 of 5 missing)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}
