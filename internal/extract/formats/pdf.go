//go:build !nopdf

package formats

import (
	"github.com/gkoos/eris/internal/extract"
	"github.com/gkoos/eris/internal/extract/pdf"
)

func init() {
	extract.Register(pdf.New())
}
