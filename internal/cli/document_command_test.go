package cli

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestDocumentCommandReturnsDocumentsAndSections(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")

	root := t.TempDir()
	copyFixtureCorpus(t, filepath.Join("testdata", "e2e-corpus"), root)
	dbPath := filepath.Join(t.TempDir(), "index.db")
	app := newTestApp(t)

	_ = captureStdout(t, func() {
		if exit := app.Run([]string{"index", "--source", "docs=" + root, "--db", dbPath, "--json"}); exit != exitCodeOK {
			t.Fatalf("index exit code: %d", exit)
		}
	})

	run := func(args ...string) map[string]any {
		t.Helper()
		out := captureStdout(t, func() {
			if exit := app.Run(append([]string{"document", "--db", dbPath, "--json"}, args...)); exit != exitCodeOK {
				t.Fatalf("document %v exit code: %d", args, exit)
			}
		})
		var payload map[string]any
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("stdout is not JSON: %v\n%s", err, out)
		}
		if payload["command"] != "document" || payload["schemaVersion"] != "1" {
			t.Fatalf("payload = %+v", payload)
		}
		return payload
	}

	payload := run("--id", "docs/1001")
	doc, _ := payload["document"].(map[string]any)
	sections, _ := doc["sections"].([]any)
	if doc["title"] != "Golden Apple Page" || doc["content"] == "" || len(sections) == 0 {
		t.Fatalf("document = %+v, want the page with content and sections", doc)
	}

	payload = run("--id", "docs/1001", "--section", "0")
	section, _ := payload["section"].(map[string]any)
	if section["text"] == "" || section["index"] != float64(0) {
		t.Fatalf("section = %+v, want section 0 with text", section)
	}

	_ = captureStderr(t, func() {
		_ = captureStdout(t, func() {
			if exit := app.Run([]string{"document", "--db", dbPath, "--id", "docs/missing", "--json"}); exit != exitCodeInvalidUsage {
				t.Fatalf("missing document exit code = %d, want %d", exit, exitCodeInvalidUsage)
			}
			if exit := app.Run([]string{"document", "--db", dbPath, "--id", "docs/1001", "--section", "99", "--json"}); exit != exitCodeInvalidUsage {
				t.Fatalf("missing section exit code = %d, want %d", exit, exitCodeInvalidUsage)
			}
			if exit := app.Run([]string{"document", "--db", dbPath, "--json"}); exit != exitCodeInvalidUsage {
				t.Fatalf("missing --id exit code = %d, want %d", exit, exitCodeInvalidUsage)
			}
		})
	})
}
