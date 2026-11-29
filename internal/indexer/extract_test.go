package indexer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

// stubFormat reads files of the made-up ".stub" type: one "breadcrumb|text" section per
// line, and a few magic bodies that make the extractor fail in the ways real parsers do.
type stubFormat struct {
	max   int64
	calls *int
}

func (s stubFormat) Extensions() []string { return []string{".stub"} }
func (s stubFormat) MaxSize() int64       { return s.max }

func (s stubFormat) Extract(ctx context.Context, r io.ReaderAt, size int64) (extract.Result, error) {
	*s.calls++

	body := make([]byte, size)
	if _, err := r.ReadAt(body, 0); err != nil && !errors.Is(err, io.EOF) {
		return extract.Result{}, err
	}

	switch text := string(body); text {
	case "PANIC":
		var nothing []int
		_ = nothing[len(text)]
	case "ENCRYPTED":
		return extract.Result{}, extract.Fail(extract.ReasonEncrypted, errors.New("password required"))
	case "EMPTY":
		return extract.Result{}, nil
	case "SLOW":
		<-ctx.Done()

		return extract.Result{}, ctx.Err()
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

func registerStub(t *testing.T, max int64) *int {
	t.Helper()

	calls := new(int)
	t.Cleanup(extract.Register(stubFormat{max: max, calls: calls}))

	return calls
}

func loadStubSource(t *testing.T, root string, opts LoadOptions) (Corpus, error) {
	t.Helper()

	return LoadSourceWith(context.Background(), Source{ID: "docs", Type: TypeFiles, Folder: root}, 0, 0, opts)
}

func documentByPath(t *testing.T, corpus Corpus, rel string) DocumentInput {
	t.Helper()

	for _, doc := range corpus.Documents {
		if doc.LocalPath == rel {
			return doc
		}
	}
	t.Fatalf("no document for %s in %d documents", rel, len(corpus.Documents))

	return DocumentInput{}
}

func TestLoadFilesReadsRegisteredDocumentTypes(t *testing.T) {
	registerStub(t, 1<<20)
	root := t.TempDir()
	writeSourceFile(t, root, "notes.md", "# Notes\n\nplain markdown")
	writeSourceFile(t, root, "sub/report.stub", "Page 1|first words\nPage 2|second words")

	corpus, err := loadStubSource(t, root, LoadOptions{})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(corpus.Documents) != 2 || corpus.Skipped != 0 {
		t.Fatalf("documents = %d, skipped = %d, want the markdown file and the document", len(corpus.Documents), corpus.Skipped)
	}

	doc := documentByPath(t, corpus, "sub/report.stub")
	if doc.ID != "docs/sub/report.stub" || doc.PageID != "sub/report.stub" || doc.SourceID != "docs" || doc.SourceType != TypeFiles {
		t.Fatalf("identity = %+v, want the id to follow the path like any files document", doc)
	}
	if doc.Title != "report" || doc.ModifiedAt == "" || doc.Unchanged {
		t.Fatalf("title = %q, modified = %q, unchanged = %v", doc.Title, doc.ModifiedAt, doc.Unchanged)
	}
	if len(doc.Chunks) != 2 || doc.Chunks[0].Section != "Page 1" || doc.Chunks[1].Section != "Page 2" || doc.Chunks[1].Text != "second words" {
		t.Fatalf("chunks = %+v, want one chunk per section under its breadcrumb", doc.Chunks)
	}
	if doc.Chunks[0].ID != ChunkID("docs/sub/report.stub", 0) {
		t.Fatalf("chunk id = %q", doc.Chunks[0].ID)
	}
}

func TestSectionsHashFollowsTheStructureAndNotOnlyTheText(t *testing.T) {
	registerStub(t, 1<<20)
	root := t.TempDir()
	writeSourceFile(t, root, "a.stub", "Page 1|same words\nPage 2|other words")
	writeSourceFile(t, root, "b.stub", "Page 2|same words\nPage 3|other words")
	writeSourceFile(t, root, "c.stub", "Page 1|same words\nPage 2|other words")

	corpus, err := loadStubSource(t, root, LoadOptions{})
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	a, b, c := documentByPath(t, corpus, "a.stub"), documentByPath(t, corpus, "b.stub"), documentByPath(t, corpus, "c.stub")
	if a.ContentHash == b.ContentHash {
		t.Fatal("the same text under other breadcrumbs must hash differently, or the stored breadcrumbs go stale")
	}
	if a.ContentHash != c.ContentHash {
		t.Fatal("the same sections in another file must hash the same")
	}
}

func TestLoadFilesSkipsDocumentsThatCannotBeExtracted(t *testing.T) {
	registerStub(t, 1<<20)
	root := t.TempDir()
	writeSourceFile(t, root, "good.stub", "Page 1|words")
	writeSourceFile(t, root, "panics.stub", "PANIC")
	writeSourceFile(t, root, "locked.stub", "ENCRYPTED")
	writeSourceFile(t, root, "blank.stub", "EMPTY")

	corpus, err := loadStubSource(t, root, LoadOptions{})
	if err != nil {
		t.Fatalf("one bad document must not stop the run: %v", err)
	}
	if len(corpus.Documents) != 1 || corpus.Documents[0].LocalPath != "good.stub" {
		t.Fatalf("documents = %+v, want only the good one", corpus.Documents)
	}
	want := map[string]int{"corrupt": 1, "encrypted": 1, "no text": 1}
	if corpus.Skipped != 3 || fmt.Sprint(corpus.SkipReasons) != fmt.Sprint(want) {
		t.Fatalf("skipped = %d, reasons = %v, want 3 and %v", corpus.Skipped, corpus.SkipReasons, want)
	}
}

func TestLoadFilesFailsWhenEveryDocumentIsSkipped(t *testing.T) {
	registerStub(t, 1<<20)
	root := t.TempDir()
	writeSourceFile(t, root, "locked.stub", "ENCRYPTED")

	if _, err := loadStubSource(t, root, LoadOptions{}); err == nil || !strings.Contains(err.Error(), "no indexable files") {
		t.Fatalf("err = %v, want a folder with nothing readable rejected as before", err)
	}
}

func TestLoadFilesReportsPartialDocuments(t *testing.T) {
	registerStub(t, 1<<20)
	root := t.TempDir()
	writeSourceFile(t, root, "cut.stub", "Page 1|what could be read\nPARTIAL")

	corpus, err := loadStubSource(t, root, LoadOptions{})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(corpus.Documents) != 1 || len(corpus.Partial) != 1 {
		t.Fatalf("documents = %d, partial = %+v, want an indexed document reported as partial", len(corpus.Documents), corpus.Partial)
	}
	if got := corpus.Partial[0]; got != (PartialDocument{Path: "cut.stub", Reason: "pages failed", Missing: 2, Total: 5}) {
		t.Fatalf("partial = %+v", got)
	}
	if corpus.Skipped != 0 {
		t.Fatalf("skipped = %d, a partial document is indexed and not skipped", corpus.Skipped)
	}
}

func TestLoadFilesAppliesTheLimitOfTheExtractor(t *testing.T) {
	calls := registerStub(t, 10)
	root := t.TempDir()
	writeSourceFile(t, root, "small.stub", "P|ok")
	writeSourceFile(t, root, "big.stub", "P|"+strings.Repeat("x", 50))

	corpus, err := loadStubSource(t, root, LoadOptions{})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(corpus.Documents) != 1 || corpus.SkipReasons["too large"] != 1 {
		t.Fatalf("documents = %d, reasons = %v, want the big file skipped as too large", len(corpus.Documents), corpus.SkipReasons)
	}
	if *calls != 1 {
		t.Fatalf("extractor calls = %d, a file over the limit must not be read", *calls)
	}
}

func TestLoadFilesLeavesTextLimitsAndReasonsAlone(t *testing.T) {
	registerStub(t, 1<<20)
	root := t.TempDir()
	writeSourceFile(t, root, "huge.txt", strings.Repeat("a", maxFileSize+1))
	writeSourceFile(t, root, "binary.txt", "a\x00b")
	writeSourceFile(t, root, "empty.md", "")
	writeSourceFile(t, root, "ok.md", "# Ok\n\nbody")

	corpus, err := loadStubSource(t, root, LoadOptions{})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := map[string]int{"too large": 1, "not text": 1, "no text": 1}
	if corpus.Skipped != 3 || fmt.Sprint(corpus.SkipReasons) != fmt.Sprint(want) {
		t.Fatalf("skipped = %d, reasons = %v, want 3 and %v", corpus.Skipped, corpus.SkipReasons, want)
	}
}

func TestLoadFilesIgnoresOfficeLockFiles(t *testing.T) {
	calls := registerStub(t, 1<<20)
	root := t.TempDir()
	writeSourceFile(t, root, "real.stub", "P|words")
	writeSourceFile(t, root, "~$real.stub", "owner name")

	corpus, err := loadStubSource(t, root, LoadOptions{})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(corpus.Documents) != 1 || corpus.Skipped != 0 || *calls != 1 {
		t.Fatalf("documents = %d, skipped = %d, calls = %d, want the lock file ignored", len(corpus.Documents), corpus.Skipped, *calls)
	}
}

func TestLoadFilesDoesNotReadUnchangedDocuments(t *testing.T) {
	calls := registerStub(t, 1<<20)
	root := t.TempDir()
	path := writeSourceFile(t, root, "a.stub", "P|words")
	writeSourceFile(t, root, "b.md", "# B\n\nbody")

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	stored := info.ModTime().UTC().Format(time.RFC3339)

	var asked []string
	corpus, err := loadStubSource(t, root, LoadOptions{Unchanged: func(id, modifiedAt string) bool {
		asked = append(asked, id+"@"+modifiedAt)

		return modifiedAt == stored
	}})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if *calls != 0 {
		t.Fatalf("extractor calls = %d, an unchanged document must not be read", *calls)
	}
	if fmt.Sprint(asked) != fmt.Sprint([]string{"docs/a.stub@" + stored}) {
		t.Fatalf("asked = %v, want only the extractor-handled file, with its stored-format modification time", asked)
	}

	doc := documentByPath(t, corpus, "a.stub")
	if !doc.Unchanged || doc.ID != "docs/a.stub" || len(doc.Chunks) != 0 || doc.ModifiedAt != stored {
		t.Fatalf("doc = %+v, want identity only", doc)
	}
	if documentByPath(t, corpus, "b.md").Unchanged {
		t.Fatal("text files are always read")
	}

	changed, err := loadStubSource(t, root, LoadOptions{Unchanged: func(string, string) bool { return false }})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if *calls != 1 || documentByPath(t, changed, "a.stub").Unchanged || len(documentByPath(t, changed, "a.stub").Chunks) != 1 {
		t.Fatalf("calls = %d, a document the store does not hold must be extracted", *calls)
	}
}

func TestLoadFilesStopsAnExtractorAtTheDeadline(t *testing.T) {
	registerStub(t, 1<<20)
	root := t.TempDir()
	writeSourceFile(t, root, "slow.stub", "SLOW")
	writeSourceFile(t, root, "fast.stub", "P|words")

	started := time.Now()
	corpus, err := loadStubSource(t, root, LoadOptions{Timeout: 30 * time.Millisecond})
	if err != nil {
		t.Fatalf("a timeout must skip the file, not stop the run: %v", err)
	}
	if len(corpus.Documents) != 1 || corpus.SkipReasons["timeout"] != 1 {
		t.Fatalf("documents = %d, reasons = %v", len(corpus.Documents), corpus.SkipReasons)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatalf("took %s", time.Since(started))
	}
}

func TestLoadFilesStopsWhenTheRunIsCancelled(t *testing.T) {
	registerStub(t, 1<<20)
	root := t.TempDir()
	writeSourceFile(t, root, "a.stub", "P|words")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := LoadSourceWith(ctx, Source{ID: "docs", Type: TypeFiles, Folder: root}, 0, 0, LoadOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation returned and not turned into a skipped file", err)
	}
}

func TestPreflightCountsRegisteredDocumentTypes(t *testing.T) {
	registerStub(t, 1<<20)
	root := t.TempDir()
	writeSourceFile(t, root, "only.stub", "P|words")

	summary, err := PreflightFiles(root)
	if err != nil || summary.PageCount != 1 {
		t.Fatalf("summary = %+v, %v, want a folder of documents to pass the preflight", summary, err)
	}
	if _, err := PreflightFiles(filepath.Join(root, "missing")); err == nil {
		t.Fatal("a missing folder must still fail")
	}
}
