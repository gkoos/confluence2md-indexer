package office

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

const (
	odfText     = "urn:oasis:names:tc:opendocument:xmlns:text:1.0"
	odfTable    = "urn:oasis:names:tc:opendocument:xmlns:table:1.0"
	odfOffice   = "urn:oasis:names:tc:opendocument:xmlns:office:1.0"
	odfManifest = "urn:oasis:names:tc:opendocument:xmlns:manifest:1.0"
)

func isODF(name xml.Name, namespace string, local string) bool {
	return name.Local == local && name.Space == namespace
}

// ODT reads OpenDocument text documents.
type ODT struct{}

// Extensions implements extract.Extractor.
func (ODT) Extensions() []string { return []string{".odt"} }

// MaxSize implements extract.Extractor.
func (ODT) MaxSize() int64 { return MaxSize }

// Extract implements extract.Extractor. Paragraphs and table rows become lines, headings give
// the sections their breadcrumbs, and footnotes follow under a "Footnotes" heading. Tracked
// deletions, comments and the generated indexes (the table of contents and the like) are left
// out.
func (ODT) Extract(ctx context.Context, r io.ReaderAt, size int64) (extract.Result, error) {
	a, err := openArchive(r, size)
	if err != nil {
		return extract.Result{}, err
	}
	if !a.has("content.xml") {
		return extract.Result{}, extract.Fail(extract.ReasonUnsupported, errors.New("the package has no OpenDocument text"))
	}
	if err := a.checkMimetype(); err != nil {
		return extract.Result{}, err
	}
	if encrypted, err := a.odfEncrypted(ctx); err != nil {
		return extract.Result{}, err
	} else if encrypted {
		return extract.Result{}, extract.Fail(extract.ReasonEncrypted, errors.New("the document is password protected"))
	}

	body := &outline{}
	walker := &odfWalker{body: body}
	if err := a.with("content.xml", func(source io.Reader) error {
		walker.x = newReader(ctx, source)

		return walker.walk()
	}); err != nil {
		return extract.Result{}, err
	}
	firstHeading := body.firstHeading

	if len(walker.notes) > 0 {
		body.addHeading(1, "Footnotes")
		for _, line := range walker.notes {
			body.addText(line)
		}
	}

	title, err := a.odfTitle(ctx)
	if err != nil {
		return extract.Result{}, err
	}
	if title == "" {
		title = firstHeading
	}

	return extract.Result{Title: title, Sections: body.result()}, nil
}

// checkMimetype refuses a package that says it is another kind of document, such as a
// spreadsheet that was given the wrong extension.
func (a *archive) checkMimetype() error {
	if !a.has("mimetype") {
		return nil
	}

	var kind []byte
	err := a.with("mimetype", func(source io.Reader) error {
		var err error
		kind, err = io.ReadAll(io.LimitReader(source, 256))

		return err
	})
	if err != nil {
		return err
	}
	if !strings.HasPrefix(string(kind), "application/vnd.oasis.opendocument.text") {
		return extract.Fail(extract.ReasonUnsupported, errors.New("the package is not an OpenDocument text"))
	}

	return nil
}

// odfEncrypted reports whether the manifest says that the content is encrypted.
func (a *archive) odfEncrypted(ctx context.Context) (bool, error) {
	if !a.has("META-INF/manifest.xml") {
		return false, nil
	}

	encrypted := false
	err := a.with("META-INF/manifest.xml", func(source io.Reader) error {
		x := newReader(ctx, source)
		path := ""
		for {
			token, err := x.next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			if start, ok := token.(xml.StartElement); ok {
				switch {
				case isODF(start.Name, odfManifest, "file-entry"):
					path = attr(start, "full-path")
				case isODF(start.Name, odfManifest, "encryption-data") && path == "content.xml":
					encrypted = true
				}
			}
		}
	})

	return encrypted, err
}

// odfTitle reads the title from meta.xml, "" when there is none.
func (a *archive) odfTitle(ctx context.Context) (string, error) {
	if !a.has("meta.xml") {
		return "", nil
	}

	title := ""
	err := a.with("meta.xml", func(source io.Reader) error {
		x := newReader(ctx, source)
		for {
			token, err := x.next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			if start, ok := token.(xml.StartElement); ok && start.Name.Local == "title" {
				text, err := x.text()
				title = strings.Join(strings.Fields(text), " ")

				return err
			}
		}
	})

	return title, err
}

// odfWalker reads the body of content.xml.
type odfWalker struct {
	x     *reader
	body  *outline
	notes noteLines

	paragraphs []*odfParagraph
	frames     []*frame
	// noteBases holds, for each footnote body being read, how many table frames were open when
	// it began, so that its paragraphs go to the notes and not to a cell around the footnote.
	noteBases []int
	started   bool
	// expanded counts the spaces that text:s counts have produced so far.
	expanded int
}

// maxExpandedSpaces bounds the spaces one document may gain from text:s counts, which a small
// archive could otherwise ask to grow by gigabytes. Past it each element gives one space.
const maxExpandedSpaces = 1 << 20

type odfParagraph struct {
	// level is the outline level of a heading, 0 for a paragraph.
	level int
	text  strings.Builder
}

func (w *odfWalker) top() *odfParagraph {
	if len(w.paragraphs) == 0 {
		return nil
	}

	return w.paragraphs[len(w.paragraphs)-1]
}

func (w *odfWalker) currentFrame() *frame {
	if len(w.frames) == 0 {
		return nil
	}

	return w.frames[len(w.frames)-1]
}

// skipped are the elements whose text is not the text of the document: comments, deleted
// text that is kept for the tracked change, the number of a footnote, and the indexes the
// program generates from the headings.
var odfSkipped = map[string]bool{
	"tracked-changes":      true,
	"annotation":           true,
	"note-citation":        true,
	"table-of-content":     true,
	"alphabetical-index":   true,
	"illustration-index":   true,
	"object-index":         true,
	"table-index":          true,
	"user-index":           true,
	"bibliography":         true,
	"page-number":          true,
	"page-count":           true,
	"sequence-decls":       true,
	"variable-decls":       true,
	"user-field-decls":     true,
	"dde-connection-decls": true,
}

func (w *odfWalker) walk() error {
	for {
		token, err := w.x.next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}

		switch t := token.(type) {
		case xml.StartElement:
			if err := w.start(t); err != nil {
				return err
			}
		case xml.EndElement:
			w.end(t)
		case xml.CharData:
			if p := w.top(); p != nil {
				p.text.WriteString(collapseSpace(string(t)))
			}
		}
	}
}

// collapseSpace turns every run of white space in running text into one space, as OpenDocument
// defines it. The spaces, tabs and line breaks that count are elements of their own.
func collapseSpace(text string) string {
	var out strings.Builder
	space := false
	for _, r := range text {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			if !space {
				out.WriteByte(' ')
			}
			space = true

			continue
		}
		space = false
		out.WriteRune(r)
	}

	return out.String()
}

func (w *odfWalker) start(t xml.StartElement) error {
	if !w.started {
		w.started = true
		if !isODF(t.Name, odfOffice, "document-content") {
			return extract.Fail(extract.ReasonUnsupported, errors.New("the part is not OpenDocument content"))
		}

		return nil
	}

	if t.Name.Space == odfText || t.Name.Space == odfOffice || t.Name.Space == odfTable {
		if odfSkipped[t.Name.Local] {
			return w.x.skip()
		}
	}

	p := w.top()
	switch {
	case isODF(t.Name, odfText, "h"):
		level, err := strconv.Atoi(attr(t, "outline-level"))
		if err != nil || level < 1 || level > 10 {
			level = 1
		}
		w.paragraphs = append(w.paragraphs, &odfParagraph{level: level})
	case isODF(t.Name, odfText, "p"):
		w.paragraphs = append(w.paragraphs, &odfParagraph{})
	case isODF(t.Name, odfText, "s") && p != nil:
		count, err := strconv.Atoi(attr(t, "c"))
		if err != nil || count < 1 {
			count = 1
		}
		n := min(count, 1000, max(maxExpandedSpaces-w.expanded, 1))
		w.expanded += n
		p.text.WriteString(strings.Repeat(" ", n))
	case isODF(t.Name, odfText, "tab") && p != nil:
		p.text.WriteByte('\t')
	case isODF(t.Name, odfText, "line-break") && p != nil:
		p.text.WriteByte('\n')
	case isODF(t.Name, odfText, "note-body"):
		w.noteBases = append(w.noteBases, len(w.frames))
	case isODF(t.Name, odfTable, "table-row"):
		w.frames = append(w.frames, &frame{row: true})
	case isODF(t.Name, odfTable, "table-cell"):
		w.frames = append(w.frames, &frame{})
	}

	return nil
}

func (w *odfWalker) end(t xml.EndElement) {
	switch {
	case isODF(t.Name, odfText, "h"), isODF(t.Name, odfText, "p"):
		if len(w.paragraphs) == 0 {
			return
		}
		p := w.paragraphs[len(w.paragraphs)-1]
		w.paragraphs = w.paragraphs[:len(w.paragraphs)-1]
		w.emit(strings.TrimSpace(p.text.String()), p.level)
	case isODF(t.Name, odfText, "note-body"):
		if len(w.noteBases) > 0 {
			w.noteBases = w.noteBases[:len(w.noteBases)-1]
		}
	case isODF(t.Name, odfTable, "table-cell"):
		cell := w.popFrame(false)
		if cell == nil {
			return
		}
		if row := w.currentFrame(); row != nil && row.row {
			row.parts = append(row.parts, strings.Join(cell.parts, " "))
		}
	case isODF(t.Name, odfTable, "table-row"):
		row := w.popFrame(true)
		if row == nil {
			return
		}
		if line := strings.Join(row.parts, "\t"); strings.TrimSpace(line) != "" {
			w.emit(line, 0)
		}
	}
}

func (w *odfWalker) popFrame(row bool) *frame {
	current := w.currentFrame()
	if current == nil || current.row != row {
		return nil
	}
	w.frames = w.frames[:len(w.frames)-1]

	return current
}

func (w *odfWalker) emit(text string, level int) {
	if text == "" {
		return
	}
	if n := len(w.noteBases); n > 0 && len(w.frames) == w.noteBases[n-1] {
		w.notes.addText(text)

		return
	}
	if cell := w.currentFrame(); cell != nil && !cell.row {
		cell.parts = append(cell.parts, text)

		return
	}
	if level > 0 {
		w.body.addHeading(level, text)

		return
	}
	w.body.addText(text)
}
