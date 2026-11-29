package formats

import (
	"github.com/gkoos/confluence2md-indexer/internal/extract"
	"github.com/gkoos/confluence2md-indexer/internal/extract/office"
)

func init() {
	extract.Register(office.DOCX{})
	extract.Register(office.ODT{})
	extract.Register(office.PPTX{})
	extract.Register(office.XLSX{})
}
