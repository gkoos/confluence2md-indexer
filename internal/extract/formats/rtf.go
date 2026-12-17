package formats

import (
	"github.com/gkoos/eris/internal/extract"
	"github.com/gkoos/eris/internal/extract/rtf"
)

func init() {
	extract.Register(rtf.Reader{})
}
