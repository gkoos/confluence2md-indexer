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
	var doc DocumentRecord
	err := inReadSnapshot(ctx, database, func(tx *sql.Tx) error {
		var err error
		if doc, err = readDocument(ctx, tx, documentID, true); err != nil {
			return err
		}
		doc.Sections, err = readSections(ctx, tx, doc.ID)
		return err
	})
	if err != nil {
		return DocumentRecord{}, err
	}
	return doc, nil
}

// GetSection returns one section of a stored document, and the document without its
// content or other sections.
func GetSection(ctx context.Context, database *sql.DB, documentID string, sectionIndex int) (DocumentRecord, SectionRecord, error) {
	var doc DocumentRecord
	section := SectionRecord{Index: sectionIndex}
	err := inReadSnapshot(ctx, database, func(tx *sql.Tx) error {
		var err error
		if doc, err = readDocument(ctx, tx, documentID, false); err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx,
			`SELECT breadcrumb, text FROM sections WHERE document_id = ? AND section_index = ?`, doc.ID, sectionIndex,
		).Scan(&section.Breadcrumb, &section.Text)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s has no section %d", ErrSectionNotFound, doc.ID, sectionIndex)
		}
		if err != nil {
			return fmt.Errorf("query section: %w", err)
		}
		return nil
	})
	if err != nil {
		return DocumentRecord{}, SectionRecord{}, err
	}
	return doc, section, nil
}

// inReadSnapshot runs read in one read-only transaction, so an incremental index run,
// which holds the same shared lock as readers, cannot commit between its queries.
func inReadSnapshot(ctx context.Context, database *sql.DB, read func(*sql.Tx) error) error {
	if database == nil {
		return fmt.Errorf("database is nil")
	}
	// ReadOnly makes the driver issue a deferred BEGIN despite _txlock=immediate.
	tx, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin read tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	return read(tx)
}

func readSections(ctx context.Context, tx *sql.Tx, documentID string) ([]SectionRecord, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT section_index, breadcrumb, text FROM sections WHERE document_id = ? ORDER BY section_index`, documentID)
	if err != nil {
		return nil, fmt.Errorf("query sections: %w", err)
	}
	defer func() { _ = rows.Close() }()

	sections := []SectionRecord{}
	for rows.Next() {
		var section SectionRecord
		if err := rows.Scan(&section.Index, &section.Breadcrumb, &section.Text); err != nil {
			return nil, fmt.Errorf("scan section: %w", err)
		}
		sections = append(sections, section)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sections: %w", err)
	}
	return sections, nil
}

// readDocument reads a document row without its sections, and without its content unless
// withContent is set.
func readDocument(ctx context.Context, tx *sql.Tx, documentID string, withContent bool) (DocumentRecord, error) {
	documentID = strings.TrimSpace(documentID)
	if documentID == "" {
		return DocumentRecord{}, fmt.Errorf("document id is empty")
	}

	doc := DocumentRecord{ID: documentID}
	var isSeed int
	columns := documentColumns + `, content_hash`
	dest := []any{
		&doc.PageID, &doc.Title, &doc.LocalPath, &doc.SpaceKey, &doc.SourceURL, &doc.CanonicalURL, &doc.Host,
		&doc.LastModifiedAt, &doc.CreatedAt, &doc.CrawledAt, &doc.Version, &doc.Depth, &doc.ParentID,
		&doc.CreatedByName, &doc.ModifiedByName, &isSeed, &doc.LinkIn, &doc.LinkOut, &doc.Attachments,
		&doc.Comments, &doc.SourceID, &doc.SourceType, &doc.ContentHash,
	}
	if withContent {
		columns += `, content`
		dest = append(dest, &doc.Content)
	}

	err := tx.QueryRowContext(ctx, `SELECT `+columns+` FROM documents WHERE id = ?`, documentID).Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return DocumentRecord{}, fmt.Errorf("%w: %s", ErrDocumentNotFound, documentID)
	}
	if err != nil {
		return DocumentRecord{}, fmt.Errorf("query document: %w", err)
	}
	doc.IsSeed = isSeed == 1

	return doc, nil
}
