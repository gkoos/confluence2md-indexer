package formats

import (
	"github.com/gkoos/confluence2md-indexer/internal/extract"
	"github.com/gkoos/confluence2md-indexer/internal/extract/doc"
)

func init() {
	extract.Register(doc.Reader{})
}
