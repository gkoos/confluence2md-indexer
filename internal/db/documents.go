package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ErrDocumentNotFound and ErrSectionNotFound report a lookup for something the index does
// not hold.
var (
	ErrDocumentNotFound = errors.New("document not found")
	ErrSectionNotFound  = errors.New("section not found")
)

// checkSections refuses a write whose sections are not numbered 0..n-1 in order, or whose
// chunks name a section the document does not have. The foreign key would refuse the
// second as well, but without saying which document or chunk was wrong.
func checkSections(sections []SectionRecord, chunks []ChunkRecord) error {
	for i, section := range sections {
		if section.Index != i {
			return fmt.Errorf("section %d has index %d; sections must be numbered from 0 in order", i, section.Index)
		}
	}
	for _, chunk := range chunks {
		if chunk.SectionIndex < 0 || chunk.SectionIndex >= len(sections) {
			return fmt.Errorf("chunk %s names section %d, but the document has %d sections", chunk.ID, chunk.SectionIndex, len(sections))
		}
	}
	return nil
}

// GetDocument returns a stored document with its content and sections.
func GetDocument(ctx context.Context, database *sql.DB, documentID string) (DocumentRecord, error) {
	doc, err := readDocument(ctx, database, documentID)
	if err != nil {
		return DocumentRecord{}, err
	}

	rows, err := database.QueryContext(ctx,
		`SELECT section_index, breadcrumb, text FROM sections WHERE document_id = ? ORDER BY section_index`, doc.ID)
	if err != nil {
		return DocumentRecord{}, fmt.Errorf("query sections: %w", err)
	}
	defer func() { _ = rows.Close() }()

	doc.Sections = []SectionRecord{}
	for rows.Next() {
		var section SectionRecord
		if err := rows.Scan(&section.Index, &section.Breadcrumb, &section.Text); err != nil {
			return DocumentRecord{}, fmt.Errorf("scan section: %w", err)
		}
		doc.Sections = append(doc.Sections, section)
	}
	if err := rows.Err(); err != nil {
		return DocumentRecord{}, fmt.Errorf("iterate sections: %w", err)
	}

	return doc, nil
}

// GetSection returns one section of a stored document, and the document without its
// content or other sections.
func GetSection(ctx context.Context, database *sql.DB, documentID string, sectionIndex int) (DocumentRecord, SectionRecord, error) {
	doc, err := readDocument(ctx, database, documentID)
	if err != nil {
		return DocumentRecord{}, SectionRecord{}, err
	}
	doc.Content = ""

	section := SectionRecord{Index: sectionIndex}
	err = database.QueryRowContext(ctx,
		`SELECT breadcrumb, text FROM sections WHERE document_id = ? AND section_index = ?`, doc.ID, sectionIndex,
	).Scan(&section.Breadcrumb, &section.Text)
	if errors.Is(err, sql.ErrNoRows) {
		return DocumentRecord{}, SectionRecord{}, fmt.Errorf("%w: %s has no section %d", ErrSectionNotFound, doc.ID, sectionIndex)
	}
	if err != nil {
		return DocumentRecord{}, SectionRecord{}, fmt.Errorf("query section: %w", err)
	}

	return doc, section, nil
}

// readDocument reads a document row with its content but without its sections.
func readDocument(ctx context.Context, database *sql.DB, documentID string) (DocumentRecord, error) {
	if database == nil {
		return DocumentRecord{}, fmt.Errorf("database is nil")
	}
	documentID = strings.TrimSpace(documentID)
	if documentID == "" {
		return DocumentRecord{}, fmt.Errorf("document id is empty")
	}

	doc := DocumentRecord{ID: documentID}
	var isSeed int
	err := database.QueryRowContext(ctx,
		`SELECT `+documentColumns+`, content_hash, content FROM documents WHERE id = ?`, documentID,
	).Scan(
		&doc.PageID, &doc.Title, &doc.LocalPath, &doc.SpaceKey, &doc.SourceURL, &doc.CanonicalURL, &doc.Host,
		&doc.LastModifiedAt, &doc.CreatedAt, &doc.CrawledAt, &doc.Version, &doc.Depth, &doc.ParentID,
		&doc.CreatedByName, &doc.ModifiedByName, &isSeed, &doc.LinkIn, &doc.LinkOut, &doc.Attachments,
		&doc.Comments, &doc.SourceID, &doc.SourceType, &doc.ContentHash, &doc.Content,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return DocumentRecord{}, fmt.Errorf("%w: %s", ErrDocumentNotFound, documentID)
	}
	if err != nil {
		return DocumentRecord{}, fmt.Errorf("query document: %w", err)
	}
	doc.IsSeed = isSeed == 1

	return doc, nil
}
