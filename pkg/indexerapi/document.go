package indexerapi

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/gkoos/confluence2md-indexer/internal/db"
)

// DocumentMetadata is the crawler metadata a document carries. Every field is omitted at
// its zero value, because the index cannot tell "not reported" from a reported zero.
type DocumentMetadata = db.DocumentMetadata

// ErrDocumentNotFound and ErrSectionNotFound are returned (wrapped) for an id or section
// index the index does not hold; test for them with errors.Is.
var (
	ErrDocumentNotFound = db.ErrDocumentNotFound
	ErrSectionNotFound  = db.ErrSectionNotFound
)

// DocumentInfo identifies a stored document.
type DocumentInfo struct {
	ID           string           `json:"documentId"`
	PageID       string           `json:"pageId"`
	Title        string           `json:"title"`
	SourceID     string           `json:"sourceId"`
	SourceType   string           `json:"sourceType"`
	SpaceKey     string           `json:"spaceKey,omitempty"`
	LocalPath    string           `json:"localPath"`
	SourceURL    string           `json:"sourceUrl,omitempty"`
	CanonicalURL string           `json:"canonicalUrl,omitempty"`
	Metadata     DocumentMetadata `json:"metadata,omitzero"`
}

// SectionSummary names one section of a document. Chars counts Unicode code points.
type SectionSummary struct {
	Index      int    `json:"index"`
	Breadcrumb string `json:"breadcrumb,omitempty"`
	Chars      int    `json:"chars"`
}

// Document is a stored document with its full content, as it was before chunking, and
// the sections that content is divided into. Chars counts Unicode code points.
type Document struct {
	DocumentInfo
	Content  string           `json:"content"`
	Chars    int              `json:"chars"`
	Sections []SectionSummary `json:"sections"`
}

// Section is one whole section of a stored document. Index is only stable for the
// revision of the document that was indexed.
type Section struct {
	Document   DocumentInfo `json:"document"`
	Index      int          `json:"index"`
	Breadcrumb string       `json:"breadcrumb,omitempty"`
	Text       string       `json:"text"`
	Chars      int          `json:"chars"`
}

// GetDocument reads one document by the documentId a search result carries.
func GetDocument(ctx context.Context, dbPath string, documentID string) (*Document, error) {
	var doc db.DocumentRecord
	err := withReadDatabase(ctx, dbPath, "document", func(database *sql.DB) error {
		var err error
		doc, err = db.GetDocument(ctx, database, documentID)
		return err
	})
	if err != nil {
		return nil, err
	}

	sections := make([]SectionSummary, 0, len(doc.Sections))
	for _, section := range doc.Sections {
		sections = append(sections, SectionSummary{
			Index: section.Index, Breadcrumb: section.Breadcrumb, Chars: utf8.RuneCountInString(section.Text),
		})
	}

	return &Document{
		DocumentInfo: documentInfo(doc),
		Content:      doc.Content,
		Chars:        utf8.RuneCountInString(doc.Content),
		Sections:     sections,
	}, nil
}

// GetSection reads one section of a document by the sectionIndex a search result carries.
func GetSection(ctx context.Context, dbPath string, documentID string, sectionIndex int) (*Section, error) {
	if sectionIndex < 0 {
		return nil, fmt.Errorf("section index must be >= 0")
	}

	var doc db.DocumentRecord
	var section db.SectionRecord
	err := withReadDatabase(ctx, dbPath, "section", func(database *sql.DB) error {
		var err error
		doc, section, err = db.GetSection(ctx, database, documentID, sectionIndex)
		return err
	})
	if err != nil {
		return nil, err
	}

	return &Section{
		Document:   documentInfo(doc),
		Index:      section.Index,
		Breadcrumb: section.Breadcrumb,
		Text:       section.Text,
		Chars:      utf8.RuneCountInString(section.Text),
	}, nil
}

func documentInfo(doc db.DocumentRecord) DocumentInfo {
	return DocumentInfo{
		ID:           doc.ID,
		PageID:       doc.PageID,
		Title:        doc.Title,
		SourceID:     doc.SourceID,
		SourceType:   doc.SourceType,
		SpaceKey:     doc.SpaceKey,
		LocalPath:    doc.LocalPath,
		SourceURL:    doc.SourceURL,
		CanonicalURL: doc.CanonicalURL,
		Metadata:     doc.Metadata(),
	}
}

// withReadDatabase takes the shared lock, opens the index and checks its schema, as
// Spaces and Stats do, so a rebuild in progress reads as ErrBusy.
func withReadDatabase(ctx context.Context, dbPath string, command string, read func(*sql.DB) error) error {
	dbPath = strings.TrimSpace(dbPath)
	if dbPath == "" {
		return fmt.Errorf("%s requires a non-empty --db path", command)
	}

	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return fmt.Errorf("resolve db path %q: %w", dbPath, err)
	}

	lock, err := db.AcquireLock(absPath, false)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()

	database, err := db.Open(absPath)
	if err != nil {
		return db.WrapBusy(err)
	}
	defer func() { _ = database.Close() }()

	if err := db.Verify(ctx, database); err != nil {
		return db.WrapBusy(err)
	}

	return db.WrapBusy(read(database))
}
