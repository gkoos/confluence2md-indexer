//go:build !nopdf

package formats

import (
	"github.com/gkoos/confluence2md-indexer/internal/extract"
	"github.com/gkoos/confluence2md-indexer/internal/extract/pdf"
)

func init() {
	extract.Register(pdf.New())
}
