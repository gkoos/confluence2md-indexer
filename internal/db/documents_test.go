package db

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func documentWithSections(id, source string, texts ...string) (DocumentRecord, []ChunkRecord) {
	doc := DocumentRecord{
		ID: id, PageID: id, SourceID: source, SourceType: "confluence", Title: "Page " + id, LocalPath: id + ".md",
		LastModifiedAt: "2026-01-10T00:00:00Z", ContentHash: "h-" + strings.Join(texts, "|"), MetadataHash: "m1",
		Content: strings.Join(texts, "\n\n"),
	}
	chunks := make([]ChunkRecord, 0, len(texts))
	for i, text := range texts {
		doc.Sections = append(doc.Sections, SectionRecord{Index: i, Breadcrumb: "Heading", Text: text})
		chunks = append(chunks, ChunkRecord{
			ID: id + ":00000" + string(rune('0'+i)), ChunkIndex: i, Text: text, ChunkHash: "c-" + text,
			Section: "Heading", SectionIndex: i,
		})
	}
	return doc, chunks
}

func count(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) int {
	t.Helper()

	var n int
	if err := database.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func TestUpsertStoresAndReadsContentAndSections(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc, chunks := documentWithSections("1", "a", "first part", "second part")
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}

	got, err := GetDocument(ctx, database, "1")
	if err != nil {
		t.Fatalf("get document: %v", err)
	}
	if got.Content != "first part\n\nsecond part" || !reflect.DeepEqual(got.Sections, doc.Sections) {
		t.Fatalf("document = %+v, want the stored content and sections", got)
	}

	sectionDoc, section, err := GetSection(ctx, database, "1", 1)
	if err != nil || section.Text != "second part" || section.Breadcrumb != "Heading" {
		t.Fatalf("section = %+v, err = %v", section, err)
	}
	if sectionDoc.Content != "" || sectionDoc.Title != "Page 1" {
		t.Fatalf("section document = %+v, want its metadata without content", sectionDoc)
	}
}

func TestSectionCascadeUsesTheChunkIndex(t *testing.T) {
	database := newTestDatabase(t)

	// The cascade from a deleted section looks chunks up by this key.
	var id, parent, unused int
	var detail string
	err := database.QueryRow(`EXPLAIN QUERY PLAN SELECT 1 FROM chunks WHERE document_id = ? AND section_index = ?`, "1", 0).
		Scan(&id, &parent, &unused, &detail)
	if err != nil || !strings.Contains(detail, "idx_chunks_document_section") {
		t.Fatalf("plan = %q, err = %v, want idx_chunks_document_section", detail, err)
	}
}

func TestReadSnapshotIgnoresACommitBetweenItsQueries(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc, chunks := documentWithSections("1", "a", "old")
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}

	err := inReadSnapshot(ctx, database, func(tx *sql.Tx) error {
		if _, err := readDocument(ctx, tx, "1", true); err != nil {
			return err
		}

		newDoc, newChunks := documentWithSections("1", "a", "new one", "new two")
		if _, _, err := UpsertDocumentWithChunks(ctx, database, newDoc, newChunks, ""); err != nil {
			return err
		}

		sections, err := readSections(ctx, tx, "1")
		if err != nil {
			return err
		}
		if len(sections) != 1 || sections[0].Text != "old" {
			t.Errorf("sections = %+v, want the revision the snapshot started on", sections)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}

	got, err := GetDocument(ctx, database, "1")
	if err != nil || len(got.Sections) != 2 {
		t.Fatalf("after the snapshot = %+v, err = %v, want the new revision", got, err)
	}
}

func TestUpsertReplacesContentSectionsAndChunksTogether(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc, chunks := documentWithSections("1", "a", "old one", "old two", "old three")
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}

	doc, chunks = documentWithSections("1", "a", "new one")
	status, written, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, "")
	if err != nil || status != "updated" || written != 1 {
		t.Fatalf("status = %q, written = %d, err = %v, want updated/1", status, written, err)
	}

	got, err := GetDocument(ctx, database, "1")
	if err != nil {
		t.Fatalf("get document: %v", err)
	}
	if got.Content != "new one" || len(got.Sections) != 1 || got.Sections[0].Text != "new one" {
		t.Fatalf("document = %+v, want only the new revision", got)
	}
	if n := count(t, ctx, database, `SELECT COUNT(*) FROM chunks WHERE document_id = ?`, "1"); n != 1 {
		t.Fatalf("chunks = %d, want 1", n)
	}
	if n := count(t, ctx, database, `SELECT COUNT(*) FROM chunks_fts`); n != 1 {
		t.Fatalf("full-text rows = %d, want 1", n)
	}
}

func TestMetadataOnlyUpdateLeavesContentSectionsChunksAndVectorsAlone(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc, chunks := documentWithSections("1", "a", "body text")
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, "identity"); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if _, err := UpsertEmbeddings(ctx, database, []EmbeddingRecord{{ChunkID: chunks[0].ID, Name: "identity", Dimension: 2, Vector: []float32{1, 0}}}); err != nil {
		t.Fatalf("embed: %v", err)
	}
	var chunkUpdated string
	if err := database.QueryRowContext(ctx, `SELECT updated_at FROM chunks WHERE id = ?`, chunks[0].ID).Scan(&chunkUpdated); err != nil {
		t.Fatalf("read chunk: %v", err)
	}

	// Same content hash, new metadata. Content and sections passed here differ on purpose:
	// a metadata-only update must not write them.
	moved := doc
	moved.MetadataHash = "m2"
	moved.Version = 9
	moved.Content = "must not be written"
	moved.Sections = []SectionRecord{{Index: 0, Text: "must not be written"}}
	status, written, err := UpsertDocumentWithChunks(ctx, database, moved, chunks, "identity")
	if err != nil || status != "metadata" || written != 0 {
		t.Fatalf("status = %q, written = %d, err = %v, want metadata/0", status, written, err)
	}

	got, err := GetDocument(ctx, database, "1")
	if err != nil {
		t.Fatalf("get document: %v", err)
	}
	if got.Version != 9 {
		t.Fatalf("version = %d, want the new metadata", got.Version)
	}
	if got.Content != "body text" || len(got.Sections) != 1 || got.Sections[0].Text != "body text" {
		t.Fatalf("document = %+v, want the content and sections untouched", got)
	}
	var after string
	if err := database.QueryRowContext(ctx, `SELECT updated_at FROM chunks WHERE id = ?`, chunks[0].ID).Scan(&after); err != nil || after != chunkUpdated {
		t.Fatalf("chunk updated_at = %q (err %v), want %q", after, err, chunkUpdated)
	}
	if n := count(t, ctx, database, `SELECT COUNT(*) FROM embeddings`); n != 1 {
		t.Fatalf("embeddings = %d, want 1", n)
	}
}

func TestUnchangedDocumentIsNotWritten(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc, chunks := documentWithSections("1", "a", "body text")
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}
	var before string
	if err := database.QueryRowContext(ctx, `SELECT updated_at FROM documents WHERE id = ?`, "1").Scan(&before); err != nil {
		t.Fatalf("read document: %v", err)
	}

	status, written, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, "")
	if err != nil || status != "skipped" || written != 0 {
		t.Fatalf("status = %q, written = %d, err = %v, want skipped/0", status, written, err)
	}
	var after string
	if err := database.QueryRowContext(ctx, `SELECT updated_at FROM documents WHERE id = ?`, "1").Scan(&after); err != nil || after != before {
		t.Fatalf("updated_at = %q (err %v), want %q", after, err, before)
	}
}

func TestDeletingDocumentsRemovesTheirSections(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	for _, seed := range []struct{ id, source string }{{"a/1", "a"}, {"a/2", "a"}, {"b/1", "b"}} {
		doc, chunks := documentWithSections(seed.id, seed.source, "one", "two")
		if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
			t.Fatalf("insert %s: %v", seed.id, err)
		}
	}

	if _, err := DeleteDocumentsNotIn(ctx, database, []string{"a/2", "b/1"}); err != nil {
		t.Fatalf("delete stale: %v", err)
	}
	if n := count(t, ctx, database, `SELECT COUNT(*) FROM sections WHERE document_id = ?`, "a/1"); n != 0 {
		t.Fatalf("sections of a deleted document = %d, want 0", n)
	}

	if _, err := RemoveSourceDocuments(ctx, database, "a"); err != nil {
		t.Fatalf("remove source: %v", err)
	}
	if n := count(t, ctx, database, `SELECT COUNT(*) FROM sections`); n != 2 {
		t.Fatalf("sections = %d, want only the two of source b", n)
	}
}

func TestUpsertRefusesChunksWithoutTheirSection(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc, chunks := documentWithSections("1", "a", "body")
	doc.Sections = nil
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err == nil || !strings.Contains(err.Error(), "names section 0") {
		t.Fatalf("error = %v, want a chunk without a section refused", err)
	}

	doc, chunks = documentWithSections("1", "a", "one", "two")
	doc.Sections[1].Index = 5
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err == nil || !strings.Contains(err.Error(), "numbered from 0") {
		t.Fatalf("error = %v, want misnumbered sections refused", err)
	}
}

func TestGetDocumentAndSectionReportWhatIsMissing(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc, chunks := documentWithSections("1", "a", "body")
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, chunks, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}

	if _, err := GetDocument(ctx, database, "missing"); !errors.Is(err, ErrDocumentNotFound) {
		t.Fatalf("error = %v, want ErrDocumentNotFound", err)
	}
	if _, _, err := GetSection(ctx, database, "missing", 0); !errors.Is(err, ErrDocumentNotFound) {
		t.Fatalf("error = %v, want ErrDocumentNotFound", err)
	}
	if _, _, err := GetSection(ctx, database, "1", 1); !errors.Is(err, ErrSectionNotFound) {
		t.Fatalf("error = %v, want ErrSectionNotFound", err)
	}
}

func TestDocumentWithoutTextHasNoSections(t *testing.T) {
	database := newTestDatabase(t)
	ctx := context.Background()

	doc := DocumentRecord{ID: "1", PageID: "1", Title: "Empty", LocalPath: "1.md", ContentHash: "h"}
	if _, _, err := UpsertDocumentWithChunks(ctx, database, doc, nil, ""); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := GetDocument(ctx, database, "1")
	if err != nil || got.Content != "" || got.Sections == nil || len(got.Sections) != 0 {
		t.Fatalf("document = %+v, err = %v, want empty content and an empty section list", got, err)
	}
}
