package formats

import (
	"github.com/gkoos/eris/internal/extract"
	"github.com/gkoos/eris/internal/extract/doc"
)

func init() {
	extract.Register(doc.Reader{})
}
