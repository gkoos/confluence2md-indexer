package formats

import (
	"github.com/gkoos/confluence2md-indexer/internal/extract"
	"github.com/gkoos/confluence2md-indexer/internal/extract/rtf"
)

func init() {
	extract.Register(rtf.Reader{})
}
