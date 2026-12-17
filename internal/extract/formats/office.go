package formats

import (
	"github.com/gkoos/eris/internal/extract"
	"github.com/gkoos/eris/internal/extract/office"
)

func init() {
	extract.Register(office.DOCX{})
	extract.Register(office.ODT{})
	extract.Register(office.PPTX{})
	extract.Register(office.XLSX{})
}
