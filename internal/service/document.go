package service

import (
	"context"

	"github.com/gkoos/confluence2md-indexer/pkg/indexerapi"
)

type (
	Document = indexerapi.Document
	Section  = indexerapi.Section
)

func GetDocument(ctx context.Context, dbPath string, documentID string) (*Document, error) {
	return indexerapi.GetDocument(ctx, dbPath, documentID)
}

func GetSection(ctx context.Context, dbPath string, documentID string, sectionIndex int) (*Section, error) {
	return indexerapi.GetSection(ctx, dbPath, documentID, sectionIndex)
}
