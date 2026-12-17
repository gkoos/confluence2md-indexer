package indexer

import (
	"reflect"
	"strings"
	"testing"
)

func loadOneDocument(t *testing.T, markdown string, chunkSize, overlap int) DocumentInput {
	t.Helper()

	docs, err := LoadDocuments(writeBreadcrumbCorpus(t, markdown), chunkSize, overlap)
	if err != nil {
		t.Fatalf("load documents: %v", err)
	}
	if len(docs) != 1 {
		t.Fatalf("documents = %d, want 1", len(docs))
	}
	return docs[0]
}

// checkChunksNameStoredSections fails when a chunk points at a section that does not exist
// or whose text does not contain it.
func checkChunksNameStoredSections(t *testing.T, doc DocumentInput) {
	t.Helper()

	for _, chunk := range doc.Chunks {
		if chunk.SectionIndex < 0 || chunk.SectionIndex >= len(doc.Sections) {
			t.Fatalf("chunk %s names section %d of %d", chunk.ID, chunk.SectionIndex, len(doc.Sections))
		}
		section := doc.Sections[chunk.SectionIndex]
		if !strings.Contains(section.Text, chunk.Text) || section.Breadcrumb != chunk.Section {
			t.Fatalf("chunk %s (%q under %q) is not part of section %+v", chunk.ID, chunk.Text, chunk.Section, section)
		}
	}
}

func TestLoadDocumentsStoresContentAndWholeSections(t *testing.T) {
	markdown := "intro above any heading\n\n# Deployment\n\n| step | owner |\n| --- | --- |\n| deploy | ops |\n\n" +
		"```yaml\n# not a heading\nkey: value\n```\n\n## Rollback\n\nundo it\n"
	doc := loadOneDocument(t, markdown, DefaultChunkSize, DefaultChunkOverlap)

	if doc.Content != strings.Trim(markdown, "\n") {
		t.Fatalf("content = %q, want the page text before chunking", doc.Content)
	}

	want := []SectionInput{
		{Index: 0, Breadcrumb: "", Text: "intro above any heading"},
		{Index: 1, Breadcrumb: "Deployment", Text: "# Deployment\n\n| step | owner |\n| --- | --- |\n| deploy | ops |\n\n```yaml\n# not a heading\nkey: value\n```"},
		{Index: 2, Breadcrumb: "Deployment > Rollback", Text: "## Rollback\n\nundo it"},
	}
	if !reflect.DeepEqual(doc.Sections, want) {
		t.Fatalf("sections = %+v, want %+v", doc.Sections, want)
	}
	checkChunksNameStoredSections(t, doc)
}

func TestRepeatedHeadingsGetDistinctSectionIndexes(t *testing.T) {
	doc := loadOneDocument(t, "## Notes\n\nfirst\n\n## Notes\n\nsecond\n", DefaultChunkSize, DefaultChunkOverlap)

	if len(doc.Sections) != 2 || doc.Sections[0].Breadcrumb != "Notes" || doc.Sections[1].Breadcrumb != "Notes" {
		t.Fatalf("sections = %+v, want two sections with the same breadcrumb", doc.Sections)
	}
	if doc.Sections[0].Index != 0 || doc.Sections[1].Index != 1 {
		t.Fatalf("indexes = %d, %d, want 0 and 1", doc.Sections[0].Index, doc.Sections[1].Index)
	}
	if doc.Chunks[0].SectionIndex != 0 || doc.Chunks[1].SectionIndex != 1 {
		t.Fatalf("chunks = %+v, want each chunk in its own section", doc.Chunks)
	}
}

func TestHeadinglessDocumentHasOneSection(t *testing.T) {
	doc := loadOneDocument(t, "just a paragraph\n\nand another\n", DefaultChunkSize, DefaultChunkOverlap)

	want := []SectionInput{{Index: 0, Text: "just a paragraph\n\nand another"}}
	if !reflect.DeepEqual(doc.Sections, want) {
		t.Fatalf("sections = %+v, want %+v", doc.Sections, want)
	}
	checkChunksNameStoredSections(t, doc)
}

func TestEmptyDocumentHasNoSectionsOrChunks(t *testing.T) {
	doc := loadOneDocument(t, "\n\n", DefaultChunkSize, DefaultChunkOverlap)

	if doc.Content != "" || len(doc.Sections) != 0 || len(doc.Chunks) != 0 {
		t.Fatalf("content = %q, sections = %+v, chunks = %+v, want none", doc.Content, doc.Sections, doc.Chunks)
	}
}

func TestLongSectionIsStoredWholeWithoutChunkOverlap(t *testing.T) {
	body := strings.Repeat("ünïcode words ", 40)
	markdown := "# Long\n\n" + body
	doc := loadOneDocument(t, markdown, 100, 30)

	if len(doc.Chunks) < 3 {
		t.Fatalf("chunks = %d, want the section split into several overlapping chunks", len(doc.Chunks))
	}
	if len(doc.Sections) != 1 || doc.Sections[0].Text != strings.TrimSpace(markdown) {
		t.Fatalf("sections = %+v, want the whole section once", doc.Sections)
	}
	checkChunksNameStoredSections(t, doc)
}

func TestExtractedDocumentStoresItsSectionsAsContent(t *testing.T) {
	registerStub(t, 1<<20)
	root := t.TempDir()
	writeSourceFile(t, root, "report.stub", "Page 1|first words\nPage 2|   \nPage 3|third words")

	corpus, err := loadStubSource(t, root, LoadOptions{})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	doc := documentByPath(t, corpus, "report.stub")

	want := []SectionInput{
		{Index: 0, Breadcrumb: "Page 1", Text: "first words"},
		{Index: 1, Breadcrumb: "Page 3", Text: "third words"},
	}
	if !reflect.DeepEqual(doc.Sections, want) {
		t.Fatalf("sections = %+v, want the non-empty sections numbered in order", doc.Sections)
	}
	if doc.Content != "first words\n\nthird words" {
		t.Fatalf("content = %q, want the sections joined", doc.Content)
	}
	checkChunksNameStoredSections(t, doc)
}
